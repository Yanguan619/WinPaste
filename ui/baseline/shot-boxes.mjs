import { chromium } from "playwright";
const exe = "C:\\Users\\11315\\AppData\\Local\\ms-playwright\\chromium_headless_shell-1248\\chrome-headless-shell-win64\\chrome-headless-shell.exe";
const browser = await chromium.launch({ executablePath: exe, timeout: 20000 });
const page = await browser.newPage({ viewport: { width: 352, height: 1200 }, deviceScaleFactor: 1 });
await page.goto("http://localhost:1422/baseline.html", { waitUntil: "domcontentloaded", timeout: 15000 });
await page.waitForTimeout(2500);
await page.evaluate(() => document.querySelector('button[title="设置"]')?.click());
await page.waitForTimeout(800);
for (const g of [0,2]) {
  await page.evaluate(() => { const hs=document.querySelectorAll(".group-header"); hs.forEach(h=>{ if(h.parentElement.classList.contains("collapsed")===false) h.click(); }); });
  await page.waitForTimeout(200);
  await page.evaluate((i) => document.querySelectorAll(".group-header")[i]?.click(), g);
  await page.waitForTimeout(500);
  const info = await page.evaluate(() => {
    const box = el => el ? (({x,y,width,height}) => ({x,y,w:width,h:height}))(el.getBoundingClientRect()) : null;
    const groups=[...document.querySelectorAll(".settings-group")];
    const last=groups[groups.length-2]||groups[groups.length-1];
    return {
      view: box(document.querySelector(".settings-view")),
      panel: box(document.querySelector(".settings-panel")),
      col: box(document.querySelector(".settings-column")),
      groups: groups.map(box),
      footer: box(document.querySelector(".settings-footer-bar")),
      footerKids: [...document.querySelector(".settings-footer-bar").children].map(box),
      last: box(last),
      sound: box(document.querySelector('.setting-item input[type="range"]')),
    };
  });
  console.log("g"+g, JSON.stringify(info));
}
await browser.close(); process.exit(0);
