import { chromium } from "playwright";
console.log("launch");
const b = await chromium.launch({ timeout: 20000 });
console.log("launched", b.version());
await b.close();
console.log("closed");
process.exit(0);
