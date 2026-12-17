import { chromium } from "playwright";
const exe = "C:\\Users\\11315\\AppData\\Local\\ms-playwright\\chromium_headless_shell-1248\\chrome-headless-shell-win64\\chrome-headless-shell.exe";
const browser = await chromium.launch({ executablePath: exe, timeout: 20000 });
const page = await browser.newPage({ viewport: { width: 352, height: 1200 }, deviceScaleFactor: 1 });
await page.goto("http://localhost:1422/baseline.html", { waitUntil: "domcontentloaded", timeout: 15000 });
await page.waitForTimeout(2500);
await page.evaluate(() => document.querySelector('button[title="设置"]')?.click());
await page.waitForTimeout(800);
await page.evaluate(() => document.querySelectorAll(".group-header")[0]?.click());
await page.waitForTimeout(500);
const info = await page.evaluate(() => {
  const box = el => el ? (({x,y,width,height}) => ({x,y,w:width,h:height}))(el.getBoundingClientRect()) : null;
  const cs = el => { const c=getComputedStyle(el); return {fs:c.fontSize,p:c.padding,bg:c.backgroundColor,bd:c.borderColor,br:c.borderRadius,ff:c.fontWeight,color:c.color}; };
  const restart=[...document.querySelectorAll("button")].find(b=>b.textContent.trim()==="重启");
  const all=[...document.querySelectorAll(".setting-item")];
  return { restart: box(restart), restartStyle: cs(restart), switchBox: box(document.querySelector(".switch")), itemHeights: all.map(e=>box(e).h) };
});
console.log(JSON.stringify(info,null,1));
await browser.close(); process.exit(0);
