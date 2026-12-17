import { chromium } from "playwright";
const exe = "C:\\Users\\11315\\AppData\\Local\\ms-playwright\\chromium_headless_shell-1248\\chrome-headless-shell-win64\\chrome-headless-shell.exe";
console.log("launch", exe);
const browser = await chromium.launch({ executablePath: exe, timeout: 20000 });
const page = await browser.newPage({ viewport: { width: 352, height: 380 }, deviceScaleFactor: 1 });
page.setDefaultTimeout(10000);
await page.goto("http://localhost:1422/baseline.html", { waitUntil: "domcontentloaded", timeout: 15000 });
await page.waitForTimeout(2500);
console.log("settings btn:", await page.evaluate(() => !!document.querySelector('button[title="设置"]')));
await page.evaluate(() => document.querySelector('button[title="设置"]')?.click());
await page.waitForTimeout(1000);
console.log("groups:", await page.evaluate(() => document.querySelectorAll('.settings-group').length));
await page.screenshot({ path: "ui/baseline/settings-collapsed.png" });
const info = await page.evaluate(() => {
  const box = el => el ? (({x,y,width,height}) => ({x,y,width,height}))(el.getBoundingClientRect()) : null;
  return {
    view: box(document.querySelector('.settings-view')),
    groups: [...document.querySelectorAll('.settings-group')].map(g => box(g)),
    headers: [...document.querySelectorAll('.group-header')].map(h => box(h)),
    footer: box(document.querySelector('.settings-footer-bar')),
    cs: (() => { const g=document.querySelector('.settings-group'); const c=getComputedStyle(g); return {margin:c.margin, border:c.border, radius:c.borderRadius, shadow:c.boxShadow, bg:c.backgroundColor}; })()
  };
});
console.log(JSON.stringify(info));
await browser.close();
console.log("done");
process.exit(0);
