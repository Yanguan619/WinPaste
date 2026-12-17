use std::sync::mpsc::{self, Receiver};
use std::thread;
use std::time::Duration;
use winpaste_core::app_state::{
    EncryptionAction, EncryptionCommand, EncryptionJob, EncryptionQueue,
};
use winpaste_core::runtime::AppHandle;

use winpaste_infra::database::DbState;

pub fn init_encryption_queue(app_handle: AppHandle) -> EncryptionQueue {
    let (tx, rx) = mpsc::channel::<EncryptionCommand>();
    thread::spawn(move || worker(app_handle, rx));
    EncryptionQueue::new(tx)
}

fn worker(app_handle: AppHandle, rx: Receiver<EncryptionCommand>) {
    while let Ok(command) = rx.recv() {
        match command {
            EncryptionCommand::Flush(done) => {
                let _ = done.send(());
            }
            EncryptionCommand::Job(job) => {
                run_job(&app_handle, job);
            }
        }
    }
}

fn run_job(app_handle: &AppHandle, job: EncryptionJob) {
    let db_state = app_handle.state::<DbState>();
    let conn = match db_state.conn.lock() {
        Ok(c) => c,
        Err(_) => {
            thread::sleep(Duration::from_millis(30));
            return;
        }
    };

    let result = match job.action {
        EncryptionAction::Encrypt => db_state.repo.encrypt_entry_with_conn(&conn, job.id),
        EncryptionAction::Decrypt => db_state.repo.decrypt_entry_with_conn(&conn, job.id),
    };

    if let Err(err) = result {
        winpaste_core::error!("encryption queue job failed (id={}): {}", job.id, err);
    }

    drop(conn);
    thread::sleep(Duration::from_millis(30));
}
