import { preview } from "vite";
import { chromium } from "playwright-core";
import assert from "node:assert/strict";
const server = await preview({ preview: { host: "127.0.0.1", port: 5283 } });
let browser;
try {
  browser = await chromium.launch({
    headless: true,
    executablePath:
      process.env.BROWSER_PATH || "C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe",
  });
  for (const width of [1440, 1024]) {
    const page = await browser.newPage({ viewport: { width, height: 1050 } });
    await page.clock.setFixedTime(new Date("2026-09-15T10:00:00+08:00"));
    const errors = [];
    page.setDefaultTimeout(12000);
    page.on("pageerror", (e) => errors.push(e.message));
    await page.addInitScript(() => localStorage.setItem("spark-console-locale", "en-US"));
    const url = server.resolvedUrls.local[0];
    await page.goto(url + "login");
    await page.locator(".ant-form .ant-select").click();
    await page.getByText("admin — Full access").click();
    await page.locator("button[type=submit]").first().click();
    await page.locator(".allocation-track").first().waitFor();
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), width);
    const snap = async (name) => {
      if (width === 1440 && process.env.UPDATE_OVERVIEW_IMAGES)
        await page.screenshot({ path: "docs/images/" + name + "-1440.png", fullPage: true });
    };
    await page.waitForTimeout(350);
    await snap("overview");
    await page.getByText("Capacity & efficiency", { exact: true }).click();
    const panel = page.locator(".capacity-panel");
    await panel.locator(".ant-table-row").first().waitFor();
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), width);
    await page.waitForTimeout(450);
    if (width === 1440)
      assert.ok(
        await panel
          .locator(".ant-table-content")
          .first()
          .evaluate((el) => el.scrollWidth <= el.clientWidth + 1),
      );
    await snap("capacity");
    await panel.getByPlaceholder("Filter owner").fill("ml-user");
    await page.waitForFunction(
      () => document.querySelectorAll(".capacity-panel .ant-table-row").length === 2,
    );
    await panel.getByText("Memory", { exact: true }).click();
    await panel.locator(".ant-table-row-expand-icon").first().click();
    await panel.getByText(/Max Pod request/).waitFor();
    const file = page.waitForEvent("download");
    await panel.getByText("Export CSV").click();
    assert.match((await file).suggestedFilename(), /capacity-.*\.csv$/);
    await page.getByText("Live overview", { exact: true }).click();
    for (const index of [1, 2, 4, 5]) {
      const card = page.locator(".stat-card").nth(index);
      const n = Number(await card.locator(".ant-statistic-content-value").innerText());
      assert.ok(n > 0);
      await card.click();
      await page.waitForURL(/applications.*scope=/);
      await page.waitForFunction(
        (n) =>
          document.querySelectorAll(".ant-table-row").length === n &&
          !document.querySelector(".ant-spin-spinning"),
        n,
      );
      if (index < 3) assert.match(page.url(), index === 1 ? /SUBMITTED/ : /SUBMISSION_FAILED/);
      else assert.match(page.url(), /from=.*to=/);
      await page.goBack();
      await page.locator(".allocation-track").first().waitFor();
    }
    await page.locator(".namespace-select").click();
    await page.locator(".ant-select-item-option").filter({ hasText: "spark-prod" }).first().click();
    await page.waitForURL(/namespace=spark-prod/);
    await page.locator(".allocation-track").first().waitFor();
    await page.waitForFunction(
      () =>
        !document.querySelector(".ant-spin-spinning") &&
        !document.querySelector("main")?.innerText.includes("spark-ml"),
    );
    await page.locator(".stat-card").nth(2).click();
    await page.waitForURL(/applications.*namespace=spark-prod/);
    await page.locator(".app-cell").first().waitFor();
    assert.ok(
      (await page.locator(".app-cell small").allInnerTexts()).every((x) => x.startsWith("spark-prod")),
    );
    await page.locator(".filter-bar button").last().click();
    await page.waitForFunction(
      () => !location.search.includes("scope=") && !location.search.includes("namespace="),
    );
    await page.waitForTimeout(850);
    await snap("applications");
    await page.locator(".app-cell a").first().click();
    await page.locator(".detail-tabs").waitFor();
    await page.getByRole("tab", { name: "YAML" }).click();
    await page.locator(".code-card pre").waitFor();
    await page.goto(url + "audit");
    await page.getByText("Export page · JSON").waitFor();
    await page.locator(".ant-table").first().waitFor();
    await page.waitForTimeout(550);
    await snap("audit");
    assert.deepEqual(errors, []);
    console.log("PASS", width);
    await page.close();
  }
} finally {
  await browser?.close();
  server.httpServer.close();
}
