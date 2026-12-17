//! Local link to the mygo UI process: a loopback TCP socket carrying
//! newline-delimited JSON both ways.
//!
//! A named pipe was the first choice, but a client started by this process gets
//! ERROR_ACCESS_DENIED from CreateFile on it while a PowerShell client on the
//! same pipe connects fine — not worth debugging further for a private channel
//! between two processes we own. Loopback has no such surprises.
//!
//! The UI reconnects on its own, so a failed write only drops the connection.

use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Mutex, OnceLock};

use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::mpsc;

use super::proto::Msg;

type Tx = mpsc::UnboundedSender<String>;
type TxSlot = Option<(u64, Tx)>;

static TX: OnceLock<Mutex<TxSlot>> = OnceLock::new();
static NEXT_CONN: AtomicU64 = AtomicU64::new(1);

fn tx_slot() -> &'static Mutex<TxSlot> {
    TX.get_or_init(|| Mutex::new(None))
}

fn set_tx(conn: u64, tx: Tx) {
    if let Ok(mut guard) = tx_slot().lock() {
        *guard = Some((conn, tx));
    }
}

fn clear_tx(conn: u64) {
    if let Ok(mut guard) = tx_slot().lock() {
        if guard.as_ref().is_some_and(|(current, _)| *current == conn) {
            *guard = None;
        }
    }
}

fn is_current(conn: u64) -> bool {
    tx_slot()
        .lock()
        .map(|guard| guard.as_ref().is_some_and(|(current, _)| *current == conn))
        .unwrap_or(false)
}

pub fn is_connected() -> bool {
    tx_slot().lock().map(|g| g.is_some()).unwrap_or(false)
}

pub fn spawn_link(mut on_msg: impl FnMut(Msg) + Send + 'static) -> std::io::Result<u16> {
    let listener = std::net::TcpListener::bind("127.0.0.1:0")?;
    let port = listener.local_addr()?.port();
    listener.set_nonblocking(true)?;

    let (msg_tx, mut msg_rx) = mpsc::unbounded_channel::<Msg>();
    winpaste_core::runtime::spawn(async move {
        while let Some(msg) = msg_rx.recv().await {
            on_msg(msg);
        }
    });

    winpaste_core::runtime::spawn(async move {
        let listener = match TcpListener::from_std(listener) {
            Ok(listener) => listener,
            Err(e) => {
                winpaste_core::error!(">>> [IPC] cannot serve 127.0.0.1:{}: {}", port, e);
                return;
            }
        };
        winpaste_core::info!(">>> [IPC] listening on 127.0.0.1:{}", port);
        loop {
            match listener.accept().await {
                Ok((stream, _)) => {
                    winpaste_core::info!(">>> [IPC] UI connected");
                    let tx = msg_tx.clone();
                    winpaste_core::runtime::spawn(serve(stream, tx));
                }
                Err(e) => {
                    winpaste_core::error!(">>> [IPC] accept failed: {}", e);
                    tokio::time::sleep(std::time::Duration::from_millis(200)).await;
                }
            }
        }
    });

    Ok(port)
}

async fn serve(stream: TcpStream, on_msg: mpsc::UnboundedSender<Msg>) {
    let conn = NEXT_CONN.fetch_add(1, Ordering::Relaxed);
    let (rd, mut wr) = tokio::io::split(stream);
    let (tx, mut rx) = mpsc::unbounded_channel::<String>();

    let writer = tokio::spawn(async move {
        while let Some(line) = rx.recv().await {
            if wr.write_all(line.as_bytes()).await.is_err() {
                break;
            }
            let _ = wr.flush().await;
        }
    });

    let mut reader = BufReader::new(rd);
    let mut line = String::new();
    let mut active = false;
    loop {
        line.clear();
        match reader.read_line(&mut line).await {
            Ok(0) => break,
            Err(e) => {
                winpaste_core::info!(">>> [IPC] read error: {}", e);
                break;
            }
            Ok(_) => {
                let trimmed = line.trim();
                if trimmed.is_empty() {
                    continue;
                }
                match serde_json::from_str::<Msg>(trimmed) {
                    Ok(msg) => {
                        if !active {
                            set_tx(conn, tx.clone());
                            active = true;
                        } else if !is_current(conn) {
                            break;
                        }
                        let _ = on_msg.send(msg);
                    }
                    Err(e) => winpaste_core::info!(">>> [IPC] bad message: {} ({})", e, trimmed),
                }
            }
        }
    }

    if active {
        clear_tx(conn);
    }
    writer.abort();
    winpaste_core::info!(">>> [IPC] UI disconnected");
}

/// Send one message to the UI. Silently drops it when no panel is connected —
/// the next show carries a full snapshot anyway.
pub fn send(msg: Msg) {
    let Ok(mut line) = serde_json::to_string(&msg) else {
        return;
    };
    line.push('\n');
    if let Ok(guard) = tx_slot().lock() {
        if let Some((_, tx)) = guard.as_ref() {
            let _ = tx.send(line);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use tokio::io::AsyncWriteExt;
    use tokio::time::{sleep, timeout, Duration};

    #[tokio::test]
    async fn connection_probe_does_not_take_over_active_ui() {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let (msg_tx, _msg_rx) = mpsc::unbounded_channel();
        tokio::spawn(async move {
            for _ in 0..2 {
                let (stream, _) = listener.accept().await.unwrap();
                tokio::spawn(serve(stream, msg_tx.clone()));
            }
        });

        let active = TcpStream::connect(addr).await.unwrap();
        let (rd, mut wr) = tokio::io::split(active);
        wr.write_all(b"{\"t\":\"ready\"}\n").await.unwrap();
        for _ in 0..20 {
            if is_connected() {
                break;
            }
            sleep(Duration::from_millis(10)).await;
        }
        assert!(is_connected(), "active UI was not promoted");

        drop(TcpStream::connect(addr).await.unwrap());
        sleep(Duration::from_millis(50)).await;

        send(Msg {
            t: "toast".to_string(),
            text: "still-active".to_string(),
            ..Default::default()
        });
        let mut reader = BufReader::new(rd);
        let mut line = String::new();
        timeout(Duration::from_secs(1), reader.read_line(&mut line))
            .await
            .expect("active UI stopped receiving after probe")
            .unwrap();
        assert!(line.contains("still-active"));

        drop(wr);
    }
}
