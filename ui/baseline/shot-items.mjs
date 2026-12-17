import { chromium } from "playwright";
const exe = "C:\\Users\\11315\\AppData\\Local\\ms-playwright\\chromium_headless_shell-1248\\chrome-headless-shell-win64\\chrome-headless-shell.exe";
const browser = await chromium.launch({ executablePath: exe, timeout: 20000 });
const page = await browser.newPage({ viewport: { width: 352, height: 1200 }, deviceScaleFactor: 1 });
await page.goto("http://localhost:1422/baseline.html", { waitUntil: "domcontentloaded", timeout: 15000 });
await page.waitForTimeout(2500);
await page.evaluate(() => document.querySelector('button[title="设置"]')?.click());
await page.waitForTimeout(800);
await page.evaluate(() => document.querySelectorAll(".group-header")[2]?.click());
await page.waitForTimeout(500);
const info = await page.evaluate(() => {
  const box = el => el ? (({x,y,width,height}) => ({x,y,w:width,h:height}))(el.getBoundingClientRect()) : null;
  return [...document.querySelectorAll(".settings-group")[2].querySelectorAll(".setting-item")].map(el => ({
    b: box(el), label: el.textContent.trim().slice(0,12), input: box(el.querySelector("input")),
  }));
});
console.log(JSON.stringify(info,null,1));
await browser.close(); process.exit(0);
