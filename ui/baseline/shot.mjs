// Captures the original React panel at the panel's own size, with the Tauri IPC
// stubbed, so it can be diffed pixel by pixel against the mygo panel.
//
//	bun run dev                      # in another shell
//	OUT=ui/baseline/legacy-352.png bun run ui/baseline/shot.mjs
//	DARK=1 OUT=ui/baseline/legacy-dark.png bun run ui/baseline/shot.mjs
//
// Needs the system Edge (Playwright's bundled Chromium may not be installed):
// WebView2 runs the same engine, so the glyph rendering matches the real app.
import { chromium } from "playwright";

const WIDTH = Number(process.env.W || 352);
const HEIGHT = Number(process.env.H || 380);
const OUT = process.env.OUT || "ui/baseline/legacy-352.png";
const DARK = process.env.DARK === "1";

const browser = await chromium.launch({ channel: "msedge" });
const page = await browser.newPage({
  viewport: { width: WIDTH, height: HEIGHT },
  deviceScaleFactor: 1, // the mygo dump renders at 1x with WINPASTE_UI_DUMP_1X
});

await page.goto("http://localhost:1422/baseline.html", { waitUntil: "networkidle" });
await page.waitForTimeout(2500); // let the fonts and the list settle

if (DARK) {
  await page.evaluate(() => {
    for (const el of [document.documentElement, document.body]) {
      el.classList.remove("light-mode");
      el.classList.add("dark-mode");
    }
    // The real window draws over a dark DWM backdrop; the mygo panel paints
    // opaque #202020, so the page needs the same color to be comparable.
    const st = document.createElement("style");
    st.textContent = "html,body{background:rgb(32,32,32)!important}";
    document.head.appendChild(st);
  });
  await page.waitForTimeout(1200);
}

await page.setViewportSize({ width: WIDTH, height: HEIGHT });
await page.waitForTimeout(600);
await page.screenshot({ path: OUT });
console.log(`saved ${OUT} (${WIDTH}x${HEIGHT}${DARK ? " dark" : ""})`);
await browser.close();
