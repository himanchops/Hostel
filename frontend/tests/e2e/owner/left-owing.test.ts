import { test, expect, type APIRequestContext, type Page } from "@playwright/test";
import { createOwner, createSiteRoomBed, createTenantViaApi, loginAs } from "../helpers/api";

const BASE = "http://localhost:8080";
const RUN_ID = Date.now().toString();

/**
 * Someone moves out still owing (owner, Dec 2026). The sheet asks whether they
 * will pay it, "No" first and picked. What isn't coming is let go with the
 * settlement: off Payments, off Overdue, and off the months it was owed for,
 * so no month reads "still owed" for good.
 *
 * Everyone here pays ₹5,000 a month from the 1st three months ago, paid the
 * first month only, and left on the 20th of last month: ₹10,000 owed.
 */

function monthStart(offset: number): string {
  const n = new Date();
  return new Date(Date.UTC(n.getUTCFullYear(), n.getUTCMonth() + offset, 1)).toISOString().slice(0, 10);
}
const day = (offset: number, d: number) => `${monthStart(offset).slice(0, 8)}${String(d).padStart(2, "0")}`;

async function leaver(request: APIRequestContext, name: string) {
  const { token } = await createOwner(request, `owing-${name}-${RUN_ID}`);
  const auth = { Authorization: `Bearer ${token}` };
  const { bedId } = await createSiteRoomBed(request, token, `owing-${name}-${RUN_ID}`);
  const tenant = await createTenantViaApi(request, token, {
    name: `${name} Test`, phone: `9${name.length}${RUN_ID.slice(-8)}`,
  });
  const post = async (path: string, data: object) => {
    const res = await request.post(`${BASE}${path}`, { headers: auth, data });
    expect(res.ok(), await res.text()).toBeTruthy();
    return res.json();
  };
  const stay = await post("/api/stays", {
    tenant_id: tenant.id, bed_id: bedId, rent_amount: 500000, deposit_amount: 0,
    rent_cycle: "monthly", start_date: monthStart(-3),
  });
  await post(`/api/stays/${stay.id}/payments`, {
    amount: 500000, payment_type: "cash", kind: "rent", payment_date: monthStart(-3),
  });
  // Left on the 20th of last month: three months billed, all of them over.
  const ended = await request.put(`${BASE}/api/stays/${stay.id}`, { headers: auth, data: { end_date: day(-1, 20) } });
  expect(ended.ok(), await ended.text()).toBeTruthy();
  const get = async (path: string) => (await request.get(`${BASE}${path}`, { headers: auth })).json();
  return { token, auth, tenantId: tenant.id as number, stayId: stay.id as number, get, post };
}

async function openSheet(page: Page, l: { token: string; tenantId: number }) {
  await loginAs(page, l.token);
  await page.goto(`/tenants/${l.tenantId}`);
  await page.getByRole("button", { name: "Settle the money" }).tap();
  const sheet = page.getByRole("dialog");
  await expect(sheet.getByText("pay the ₹10,000?")).toBeVisible();
  return sheet;
}

async function months(l: { get: (p: string) => Promise<{ revenue: { month: string }[] }> }) {
  const ins = await l.get("/api/insights?months=6");
  const by = (o: number) => ins.revenue.find((r) => r.month === monthStart(o).slice(0, 7)) as unknown as
    { expected_paise: number; collected_paise: number; waived_paise: number };
  return [by(-3), by(-2), by(-1)].map((r) => [r.expected_paise, r.collected_paise, r.waived_paise]);
}

test.describe("Leaving with rent unpaid", () => {
  test.use({ viewport: { width: 768, height: 1024 }, hasTouch: true, isMobile: true });

  test("no, they won't pay: gone from Payments, Overdue and every month of Insights", async ({ page, request }) => {
    const l = await leaver(request, "Ravi");
    const sheet = await openSheet(page, l);
    // First, and already picked.
    const answers = sheet.getByRole("group", { name: "Will they pay it?" }).getByRole("button");
    await expect(answers.first()).toContainText("No, they won’t pay");
    await expect(answers.first()).toHaveAttribute("aria-pressed", "true");
    await sheet.getByRole("button", { name: "Settle · ₹10,000 won’t be paid" }).tap();
    const ask = page.getByRole("dialog").filter({ hasText: "₹10,000 won’t be paid, so it’s let go." });
    await ask.getByRole("button", { name: "Settle", exact: true }).tap();
    await expect(page.getByText("Ravi settled · ₹10,000 let go")).toBeVisible();

    // Their page: nothing owed, and what was let go is on the record.
    await expect(page.getByText("Left owing ₹10,000")).toBeVisible();
    await expect(page.getByRole("button", { name: /^Open ₹10,000 let go/ })).toBeVisible();
    expect((await l.get(`/api/tenants/${l.tenantId}/summary`)).balance).toBe(0);
    expect((await l.get("/api/payments/board")).moved_out).toEqual([]);
    expect((await l.get("/api/dashboard")).revenue.overdue_amount).toBe(0);

    // Two months unpaid, ₹5,000 off each, not ₹10,000 off the last.
    expect(await months(l)).toEqual([[500000, 500000, 0], [0, 0, 500000], [0, 0, 500000]]);
    await page.goto("/insights");
    await expect(page.getByText("−₹5,000 let go")).toHaveCount(2);
    await expect(page.getByText(/₹[\d,]+ still owed/)).toHaveCount(0);
    const detail = await l.get(`/api/insights/months/${monthStart(-2).slice(0, 7)}`);
    expect(detail.rent_entries.map((e: { kind: string; amount_paise: number }) => [e.kind, e.amount_paise]))
      .toEqual([["waived", 500000]]);
  });

  test("yes, later: stays on Payments and in the months it is for", async ({ page, request }) => {
    const l = await leaver(request, "Imran");
    const sheet = await openSheet(page, l);
    await sheet.getByRole("button", { name: /Yes, later/ }).tap();
    await sheet.getByRole("button", { name: "Settle · they owe ₹10,000" }).tap();
    await page.getByRole("dialog").filter({ hasText: "stays on Payments" })
      .getByRole("button", { name: "Settle", exact: true }).tap();
    await expect(page.getByText("Imran settled · owes ₹10,000")).toBeVisible();

    expect((await l.get("/api/payments/board")).moved_out[0].balance_paise).toBe(1000000);
    expect(await months(l)).toEqual([[500000, 500000, 0], [500000, 0, 0], [500000, 0, 0]]);
  });

  test("only some: the rest is let go, and paying it squares every month", async ({ page, request }) => {
    const l = await leaver(request, "Suresh");
    const sheet = await openSheet(page, l);
    await sheet.getByRole("button", { name: /Only some of it/ }).tap();
    const amount = sheet.getByLabel("How much will they pay? (₹)");
    await expect(sheet.getByRole("button", { name: "Settle", exact: true })).toBeDisabled();
    await amount.fill("10000");
    await expect(sheet.getByText("Enter less than ₹10,000, like 1000.")).toBeVisible();
    await amount.fill("2000");
    await expect(sheet.getByText("₹8,000 is let go.")).toBeVisible();
    await sheet.getByRole("button", { name: "Settle · they owe ₹2,000" }).tap();
    await page.getByRole("dialog").filter({ hasText: "₹8,000 won’t be paid" })
      .getByRole("button", { name: "Settle", exact: true }).tap();
    await expect(page.getByText("Suresh settled · owes ₹2,000")).toBeVisible();

    expect((await l.get("/api/payments/board")).moved_out[0].balance_paise).toBe(200000);
    expect(await months(l)).toEqual([[500000, 500000, 0], [200000, 0, 300000], [0, 0, 500000]]);

    await l.post(`/api/stays/${l.stayId}/payments`, { amount: 200000, payment_type: "cash", kind: "rent" });
    expect((await l.get("/api/payments/board")).moved_out).toEqual([]);
    expect(await months(l)).toEqual([[500000, 500000, 0], [200000, 200000, 300000], [0, 0, 500000]]);
  });

  test("paying after being let off counts as the oldest month's rent", async ({ request }) => {
    const l = await leaver(request, "Surprise");
    await l.post(`/api/stays/${l.stayId}/settlement`, { adjustments: [], refund_paise: -1000000, let_go_paise: 1000000 });
    await l.post(`/api/stays/${l.stayId}/payments`, { amount: 300000, payment_type: "cash", kind: "rent" });
    expect(await months(l)).toEqual([[500000, 500000, 0], [300000, 300000, 200000], [0, 0, 500000]]);
    expect((await l.get("/api/payments/board")).moved_out).toEqual([]);
    expect((await l.get(`/api/tenants/${l.tenantId}/summary`)).balance).toBe(0);
  });

  test("the question fits a phone", async ({ page, request }) => {
    const l = await leaver(request, "Phone");
    await page.setViewportSize({ width: 375, height: 812 });
    const sheet = await openSheet(page, l);
    await sheet.getByRole("button", { name: /Only some of it/ }).tap();
    await sheet.getByLabel("How much will they pay? (₹)").fill("2000");
    const wide = await sheet.evaluate((el) => [el, ...el.querySelectorAll("*")].filter((e) => {
      const r = e.getBoundingClientRect();
      return r.width > 0 && r.right > innerWidth + 1;
    }).length);
    expect(wide).toBe(0);
  });

  test("a broken chair let go never lowers a month's rent", async ({ request }) => {
    const l = await leaver(request, "Chair");
    await l.post(`/api/stays/${l.stayId}/settlement`, {
      adjustments: [{ label: "Broken chair", amount_paise: -150000 }], refund_paise: -1150000, let_go_paise: 1150000,
    });
    expect((await l.get(`/api/tenants/${l.tenantId}/summary`)).balance).toBe(0);
    expect(await months(l)).toEqual([[500000, 500000, 0], [0, 0, 500000], [0, 0, 500000]]);
  });

  test("more than they owe is refused; undoing the settlement brings back what was let go", async ({ page, request }) => {
    const l = await leaver(request, "Undo");
    const bad = await request.post(`${BASE}/api/stays/${l.stayId}/settlement`, {
      headers: l.auth, data: { adjustments: [], refund_paise: -1000000, let_go_paise: 1000001 },
    });
    expect(bad.status()).toBe(400);
    expect((await bad.json()).error).toContain("₹10,000");

    await l.post(`/api/stays/${l.stayId}/settlement`, { adjustments: [], refund_paise: -1000000, let_go_paise: 1000000 });
    await loginAs(page, l.token);
    await page.goto(`/tenants/${l.tenantId}`);
    await page.getByRole("button", { name: "Undo settlement…" }).tap();
    const ask = page.getByRole("dialog").filter({ hasText: "What you let go is owed again." });
    await ask.getByRole("button", { name: "Undo settlement" }).tap();
    await expect(page.getByText("Settlement undone")).toBeVisible();

    expect(await l.get(`/api/stays/${l.stayId}/waivers`)).toEqual([]);
    expect((await l.get(`/api/stays/${l.stayId}/settlement-preview`)).dues_paise).toBe(1000000);
  });
});
