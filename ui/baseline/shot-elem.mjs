import { chromium } from "playwright";
const exe = "C:\\Users\\11315\\AppData\\Local\\ms-playwright\\chromium_headless_shell-1248\\chrome-headless-shell-win64\\chrome-headless-shell.exe";
const [,, out, group] = process.argv;
const browser = await chromium.launch({ executablePath: exe, timeout: 20000 });
const page = await browser.newPage({ viewport: { width: 352, height: 1200 }, deviceScaleFactor: 1 });
page.setDefaultTimeout(10000);
await page.goto("http://localhost:1422/baseline.html", { waitUntil: "domcontentloaded", timeout: 15000 });
await page.waitForTimeout(2500);
await page.evaluate(() => document.querySelector('button[title="设置"]')?.click());
await page.waitForTimeout(800);
if (group && group !== "none") {
  await page.evaluate((i) => document.querySelectorAll(".group-header")[i]?.click(), Number(group));
  await page.waitForTimeout(500);
}
const el = await page.$(".settings-view");
console.log("element", await el.boundingBox());
await el.screenshot({ path: out });
await browser.close();
process.exit(0);
