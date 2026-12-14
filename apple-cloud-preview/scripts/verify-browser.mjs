#!/usr/bin/env node
/**
 * Headless Playwright browser verification for AppHall Cloud Preview closed-loop UI.
 * Used both locally and in GitHub Actions CI (`web-closed-loop-browser-verify`).
 */
import { chromium } from "playwright";

const BASE_URL = process.env.VERIFY_BASE_URL || "http://127.0.0.1:19092";

async function main() {
  const browser = await chromium.launch({ headless: true });
  const errors = [];

  try {
    // 1. Desktop Build Studio verification
    const desktopCtx = await browser.newContext({ viewport: { width: 1366, height: 900 } });
    const desktopPage = await desktopCtx.newPage();
    desktopPage.on("console", (msg) => {
      if (msg.type() === "error") errors.push(`[desktop console] ${msg.text()}`);
    });
    desktopPage.on("pageerror", (err) => errors.push(`[desktop pageerror] ${err.message}`));

    await desktopPage.goto(`${BASE_URL}/`, { waitUntil: "networkidle" });
    await desktopPage.waitForFunction(
      () => document.getElementById("cluster-health-text")?.textContent?.includes("1 台"),
      { timeout: 10000 }
    );
    const qrSvgCount = await desktopPage.locator("#qr-svg-box svg").count();
    if (qrSvgCount !== 1) throw new Error("Expected scannable QR SVG on Build Studio");
    console.log("PASS [Browser 1/3]: Desktop Build Studio loaded with online node & QR SVG.");

    // 2. Mobile Closed-Loop Preview -> Feedback -> Self-Heal -> Hot Reload v2 -> Diff -> Rollback v1
    const mobileCtx = await browser.newContext({ viewport: { width: 390, height: 844 } });
    const mobilePage = await mobileCtx.newPage();
    mobilePage.on("console", (msg) => {
      if (msg.type() === "error") errors.push(`[mobile console] ${msg.text()}`);
    });
    mobilePage.on("pageerror", (err) => errors.push(`[mobile pageerror] ${err.message}`));

    await mobilePage.goto(`${BASE_URL}/m.html?build=bld-ios-finpulse`, { waitUntil: "domcontentloaded" });
    await mobilePage.waitForFunction(
      () => document.getElementById("status-overlay")?.hidden === true,
      { timeout: 10000 }
    );
    const initRev = await mobilePage.locator("#btn-rev-badge").textContent();
    if (initRev?.trim() !== "v1") throw new Error(`Expected initial revision v1, got ${initRev}`);

    // Open Feedback Sheet, verify Claude/Codex/Antigravity selector, select antigravity + self-healing, submit!
    await mobilePage.click("#btn-ios-feedback");
    const optValues = await mobilePage.locator("#feedback-coder-provider option").evaluateAll((els) => els.map((e) => e.value));
    for (const req of ["claude-code", "codex", "antigravity", "claude-api"]) {
      if (!optValues.includes(req)) throw new Error(`Missing mobile coder provider option: ${req}`);
    }
    await mobilePage.selectOption("#feedback-coder-provider", "antigravity");
    await mobilePage.fill("#feedback-comment-input", "把主按钮改成翡翠绿大圆角，文案改为「立即确认」");
    await mobilePage.check("#feedback-simulate-heal");
    await mobilePage.click("#btn-feedback-submit");

    // Wait for automatic zero-disconnect hot reload to v2!
    await mobilePage.waitForFunction(
      () => document.getElementById("btn-rev-badge")?.textContent?.trim() === "v2",
      { timeout: 15000 }
    );
    const toastText = await mobilePage.locator("#loop-toast-text").textContent();
    if (!toastText?.includes("v2")) throw new Error(`Expected hot-reload v2 toast, got: ${toastText}`);
    console.log(`PASS [Browser 2/3]: Mobile closed-loop hot-reloaded in place (${toastText}).`);

    // Open Diff & Revision drawer -> verify Unified Diff & PR Draft -> rollback in place to v1
    await mobilePage.click("#btn-toast-diff");
    await mobilePage.waitForFunction(
      () => document.getElementById("diff-code-box")?.textContent?.includes("#10b981"),
      { timeout: 8000 }
    );
    await mobilePage.click("#btn-generate-pr");
    await mobilePage.waitForFunction(
      () => document.getElementById("diff-code-box")?.textContent?.includes("Branch: preview/"),
      { timeout: 8000 }
    );
    await mobilePage.click("#btn-rev-v1");
    await mobilePage.waitForFunction(
      () => document.getElementById("btn-rev-badge")?.textContent?.trim() === "v1",
      { timeout: 10000 }
    );
    await mobilePage.click("#btn-end-session");

    // 3. Confirm Desktop Build Studio closed-loop panel shows the completed feedback iteration
    await desktopPage.reload({ waitUntil: "networkidle" });
    await desktopPage.waitForFunction(
      () => document.getElementById("feedback-container")?.textContent?.includes("已原位热更新至 v2"),
      { timeout: 10000 }
    );
    console.log("PASS [Browser 3/3]: Diff, PR Draft, v1 Rollback & Desktop Closed-Loop audit log verified.");

    if (errors.length > 0) {
      throw new Error(`Console/Page errors detected:\n${errors.join("\n")}`);
    }
    console.log("ALL BROWSER CLOSED-LOOP VERIFICATION CHECKS PASSED WITH 0 ERRORS!");
  } finally {
    await browser.close();
  }
}

main().catch((err) => {
  console.error("BROWSER VERIFICATION FAILED:", err);
  process.exit(1);
});
