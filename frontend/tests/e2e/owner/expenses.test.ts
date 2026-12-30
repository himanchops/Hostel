import { test, expect, type APIRequestContext } from "@playwright/test";
import { createOwner, createSiteRoomBed, createTenantViaApi, loginAs } from "../helpers/api";

const BASE = "http://localhost:8080";
const RUN_ID = Date.now().toString();

/**
 * What the hostel costs and what is left (owner, Dec 2026; migration 019).
 * Expenses are typed in from the dashboard or Insights, "Other" always says
 * what it was, and a monthly bill reminds but never enters itself.
 */

const iso = (d: Date) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
function day(offset: number): Date {
  const n = new Date();
  return new Date(n.getFullYear(), n.getMonth(), n.getDate() + offset);
}
const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
const short = (d: Date) => `${d.getDate()} ${MONTHS[d.getMonth()]}`;
/** The same day a month earlier, or that month's last day. */
function monthBefore(d: Date): Date {
  const last = new Date(d.getFullYear(), d.getMonth(), 0);
  return new Date(last.getFullYear(), last.getMonth(), Math.min(d.getDate(), last.getDate()));
}

type Auth = Record<string, string>;
async function owner(request: APIRequestContext, id: string) {
  const { token } = await createOwner(request, `exp-${id}-${RUN_ID}`);
  return { token, auth: { Authorization: `Bearer ${token}` } };
}
async function spend(request: APIRequestContext, auth: Auth, data: object) {
  const res = await request.post(`${BASE}/api/expenses`, { headers: auth, data });
  expect(res.ok(), await res.text()).toBeTruthy();
  return res.json();
}
const get = async (request: APIRequestContext, auth: Auth, path: string) =>
  (await request.get(`${BASE}${path}`, { headers: auth })).json();

test.describe("Expenses", () => {
  test.use({ viewport: { width: 768, height: 1024 }, hasTouch: true, isMobile: true });

  test("what is left counts rent and kept deposits, never a deposit still held", async ({ page, request }) => {
    const { token, auth } = await owner(request, "left");
    const { bedId } = await createSiteRoomBed(request, token, `exp-${RUN_ID}`);
    const today = iso(day(0));

    // Stays: ₹9,000 rent and a ₹5,000 deposit, still held.
    // Leaves today with no notice: ₹6,000 rent, and their ₹3,000 deposit kept.
    const stays: number[] = [];
    for (const [name, phone, bed, rent, deposit] of [
      ["Stays", "9811100001", bedId, 900000, 500000], ["Leaves", "9811100002", null, 600000, 300000],
    ] as const) {
      const tenant = await createTenantViaApi(request, token, { name, phone });
      const stay = await (await request.post(`${BASE}/api/stays`, {
        headers: auth,
        data: { tenant_id: tenant.id, bed_id: bed ?? undefined, rent_amount: rent, deposit_amount: deposit, rent_cycle: "monthly", start_date: today },
      })).json();
      if (!bed) {
        // A bed of their own, so they lived here and are billed.
        const other = await createSiteRoomBed(request, token, `exp2-${RUN_ID}`);
        expect((await request.put(`${BASE}/api/stays/${stay.id}/assign-bed`, { headers: auth, data: { bed_id: other.bedId } })).ok()).toBeTruthy();
      }
      for (const [kind, amount] of [["rent", rent], ["deposit", deposit]] as const) {
        expect((await request.post(`${BASE}/api/stays/${stay.id}/payments`, {
          headers: auth, data: { amount, kind, payment_type: "cash", payment_date: today },
        })).ok()).toBeTruthy();
      }
      stays.push(stay.id);
    }
    const settled = await request.post(`${BASE}/api/stays/${stays[1]}/settlement`, {
      headers: auth,
      data: { end_date: today, refund_paise: 0, adjustments: [{ label: "Deposit kept: no notice", amount_paise: -300000 }] },
    });
    expect(settled.ok(), await settled.text()).toBeTruthy();

    // With nothing entered, no profit is claimed.
    await loginAs(page, token);
    await page.goto("/insights?view=expenses");
    await expect(page.getByText("no expenses entered").first()).toBeVisible();
    // Each view says what it counts, so two figures for one month aren't a puzzle.
    for (const [view, line] of [
      ["Rent", "Rent for each month, whenever it was paid."],
      ["All money", "All money from tenants, by the day it came in. Deposits included."],
      ["After expenses", "What you keep after costs. Deposits you hold aren’t counted."],
    ]) {
      await page.getByRole("button", { name: view, exact: true }).tap();
      await expect(page.getByText(line)).toBeVisible();
    }
    await expect(page.getByText("add what you spend to see this")).toBeVisible();

    // One of the app's own, from Insights. The list is the one the owner chose.
    await page.getByRole("button", { name: "Add expense" }).tap();
    let sheet = page.getByRole("dialog");
    await sheet.getByRole("button", { name: /^Save/ }).tap();
    await expect(sheet.getByText("Type the amount in rupees, like 2500.")).toBeVisible();
    await sheet.getByLabel("Amount (₹)").fill("4,000");
    await sheet.getByRole("button", { name: "Save ₹4,000" }).tap();
    await expect(sheet.getByText("Pick what it was for.")).toBeVisible();
    await expect(sheet.getByRole("group", { name: "What was it for?" }).getByRole("button"))
      .toHaveText(["Electricity", "Water", "Internet", "Staff", "Cleaning", "Other"]);
    await sheet.getByRole("button", { name: "Water" }).tap();
    await sheet.getByLabel("Note (optional)").fill("Two tankers");
    await sheet.getByRole("button", { name: "Save ₹4,000" }).tap();
    await expect(page.getByText("₹4,000 for Water saved")).toBeVisible();

    // Something of the owner's own, from the dashboard. "Other" must say what.
    await page.goto("/dashboard");
    await page.getByRole("button", { name: "Add expense" }).tap();
    sheet = page.getByRole("dialog");
    await sheet.getByLabel("Amount (₹)").fill("2500");
    await sheet.getByRole("button", { name: "Other", exact: true }).tap();
    await sheet.getByRole("button", { name: "Save ₹2,500" }).tap();
    await expect(sheet.getByText("Say what it was for, like Painting.")).toBeVisible();
    await sheet.getByLabel("What was it?").fill("Painting");
    await sheet.getByRole("button", { name: "Save ₹2,500" }).tap();
    await expect(page.getByText("₹2,500 for Painting saved")).toBeVisible();

    // Earned 9,000 + 6,000 + 3,000 kept = 18,000. Less 2,500 and 4,000.
    const row = (await get(request, auth, "/api/insights?months=1")).revenue[0];
    expect(row).toMatchObject({
      earned_paise: 1800000, kept_paise: 300000, spent_paise: 650000, expense_count: 2,
      net_in_paise: 2300000, // All money is what it always was, deposit included
    });
    await page.goto("/insights?view=expenses");
    await expect(page.getByText("₹11,500").first()).toBeVisible();
    await expect(page.getByText("most on Water, ₹4,000")).toBeVisible();
    await page.locator("tbody button").first().tap();
    await expect(page.getByText("Rent received ₹15,000")).toBeVisible();
    await expect(page.getByText("Kept at move-out ₹3,000")).toBeVisible();

    // The name is a button now, and tapping the line corrects it.
    await page.getByRole("button", { name: /^Open ₹2,500 for Painting/ }).tap();
    sheet = page.getByRole("dialog", { name: "Change expense" });
    await expect(sheet.getByRole("button", { name: "Painting", exact: true })).toHaveAttribute("aria-pressed", "true");
    await sheet.getByLabel("Amount (₹)").fill("3000");
    await sheet.getByRole("button", { name: "Save ₹3,000" }).tap();
    await expect(page.getByRole("button", { name: /^Open ₹3,000 for Painting/ })).toBeVisible();
    await expect(page.getByText("Left: ₹11,000")).toBeVisible();

    await page.getByRole("button", { name: /^Open ₹4,000 for Water/ }).tap();
    await page.getByRole("dialog", { name: "Change expense" }).getByRole("button", { name: "Delete…" }).tap();
    await page.getByRole("dialog").filter({ hasText: "entered by mistake" }).getByRole("button", { name: "Delete", exact: true }).tap();
    await expect(page.getByText("Expense deleted")).toBeVisible();
    await expect(page.getByText("Left: ₹15,000")).toBeVisible();
  });

  test("a monthly bill reminds a week before, and entering it clears it", async ({ page, request }) => {
    const { token, auth } = await owner(request, "bill");
    const soon = day(3);
    // Last month's, typed in through the form with the tick.
    await loginAs(page, token);
    await page.goto("/insights?view=expenses");
    await page.getByRole("button", { name: "Add expense" }).tap();
    let sheet = page.getByRole("dialog");
    await sheet.getByLabel("Amount (₹)").fill("31000");
    await sheet.getByRole("button", { name: "Electricity" }).tap();
    await sheet.getByRole("button", { name: "Another day" }).tap();
    await sheet.getByLabel("Date").fill(iso(monthBefore(soon)));
    await sheet.getByLabel("Comes every month").check();
    // Offered the day this one was paid.
    await expect(sheet.getByLabel("Due around day")).toHaveValue(String(monthBefore(soon).getDate()));
    await sheet.getByLabel("Due around day").fill("40");
    await sheet.getByRole("button", { name: "Save ₹31,000" }).tap();
    await expect(sheet).toBeVisible();
    await sheet.getByLabel("Due around day").fill(String(soon.getDate()));
    await sheet.getByRole("button", { name: "Save ₹31,000" }).tap();

    await expect(page.getByText(`due ${short(soon)} · ₹31,000 last time`)).toBeVisible();
    await page.goto("/dashboard");
    await page.getByRole("link", { name: /monthly bill not entered yet/ }).tap();
    await expect(page.getByRole("button", { name: "After expenses" })).toHaveAttribute("aria-pressed", "true");

    // Last month's amount is there to type over; nothing was entered on its own.
    await page.getByRole("button", { name: "Enter Electricity" }).tap();
    sheet = page.getByRole("dialog", { name: `Electricity, due ${short(soon)}` });
    await expect(sheet.getByLabel("Amount (₹)")).toHaveValue("31000");
    await expect(sheet.getByLabel("Comes every month")).toBeChecked();
    await sheet.getByLabel("Amount (₹)").fill("28750");
    await sheet.getByRole("button", { name: "Save ₹28,750" }).tap();
    await expect(page.getByText("₹28,750 for Electricity saved")).toBeVisible();
    await expect(page.getByText("Monthly bills to enter")).toHaveCount(0);
    expect((await get(request, auth, "/api/dashboard")).alerts.bills_due).toBe(0);
  });

  test("a bill can be skipped for a month, or stopped", async ({ page, request }) => {
    const { token, auth } = await owner(request, "skip");
    const late = day(-2);
    for (const name of ["Staff", "Tanker water"]) {
      await spend(request, auth, { name, amount: 1200000, paid_on: iso(monthBefore(late)), monthly: true, due_day: late.getDate() });
    }
    await loginAs(page, token);
    await page.goto("/insights?view=expenses");
    await expect(page.getByText(`was due ${short(late)}`)).toHaveCount(2);

    await page.getByRole("button", { name: "No Staff bill this month" }).tap();
    await page.getByRole("dialog").getByRole("button", { name: /^Skip / }).tap();
    await expect(page.getByRole("button", { name: "Enter Staff" })).toHaveCount(0);
    await page.getByRole("button", { name: "No Tanker water bill this month" }).tap();
    await page.getByRole("dialog").getByRole("button", { name: "Stop reminding me" }).tap();
    await expect(page.getByText("Monthly bills to enter")).toHaveCount(0);

    // Skipped is still a monthly bill; stopped is not. Both expenses stay.
    const form = await get(request, auth, "/api/expenses/form");
    expect(form.bills.map((b: { name: string }) => b.name)).toEqual(["Staff"]);
    expect(form.own).toContain("Tanker water");
  });

  test("a button the owner added can be removed, and its expenses stay", async ({ page, request }) => {
    const { token, auth } = await owner(request, "button");
    const paid_on = iso(day(0));
    await spend(request, auth, { name: "Sofa repair", amount: 300000, paid_on });
    await spend(request, auth, { name: "Painting", amount: 900000, paid_on });
    await loginAs(page, token);
    await page.goto("/insights?view=expenses");
    const buttons = () => page.getByRole("dialog").getByRole("group", { name: "What was it for?" }).getByRole("button");

    await page.getByRole("button", { name: "Add expense" }).tap();
    const sheet = page.getByRole("dialog");
    await expect(buttons()).toHaveText(["Electricity", "Water", "Internet", "Staff", "Cleaning", "Painting", "Sofa repair", "Other"]);
    // The app's own stay: only the owner's offer it.
    await sheet.getByRole("button", { name: "Staff" }).tap();
    await expect(sheet.getByRole("button", { name: /^Remove the/ })).toHaveCount(0);
    await sheet.getByRole("button", { name: "Sofa repair" }).tap();
    // Clear of the buttons above it, so a low tap on one can't remove it.
    const box = async (name: string) => (await sheet.getByRole("button", { name, exact: true }).boundingBox())!;
    const chip = await box("Sofa repair");
    expect((await box("Remove the Sofa repair button")).y).toBeGreaterThanOrEqual(chip.y + chip.height);
    await sheet.getByRole("button", { name: "Remove the Sofa repair button" }).tap();
    await expect(page.getByText("Sofa repair button removed. Its expenses stay.")).toBeVisible();
    await expect(buttons()).toHaveText(["Electricity", "Water", "Internet", "Staff", "Cleaning", "Painting", "Other"]);
    await sheet.getByRole("button", { name: "Close" }).tap();

    // The expense is untouched, and opening it still says what it was for.
    await page.locator("tbody button").first().tap();
    await page.getByRole("button", { name: /^Open ₹3,000 for Sofa repair/ }).tap();
    await expect(buttons().filter({ hasText: "Sofa repair" })).toHaveAttribute("aria-pressed", "true");
    await sheet.getByLabel("Note (optional)").fill("Reception");
    await sheet.getByRole("button", { name: "Save ₹3,000" }).tap();
    await expect(page.getByText("Expense changed")).toBeVisible();
    const own = async () => (await get(request, auth, "/api/expenses/form")).own;
    expect(await own()).toEqual(["Painting"]);

    // Typed again, it is a button again.
    await spend(request, auth, { name: "sofa REPAIR", amount: 100000, paid_on });
    expect(await own()).toEqual(["Sofa repair", "Painting"]);

    const hide = (name: string) => request.post(`${BASE}/api/expenses/hide-name`, { headers: auth, data: { name } });
    expect((await hide("Staff")).status()).toBe(400);
    expect((await hide("Never entered")).status()).toBe(404);
  });

  test("removing the button of a monthly bill keeps its reminder", async ({ request }) => {
    const { auth } = await owner(request, "button-bill");
    const due = day(1);
    const bill = { name: "Lift service", amount: 200000, due_day: due.getDate(), monthly: true };
    await spend(request, auth, { ...bill, paid_on: iso(monthBefore(due)) });
    expect((await request.post(`${BASE}/api/expenses/hide-name`, { headers: auth, data: { name: "Lift service" } })).status()).toBe(204);
    let form = await get(request, auth, "/api/expenses/form");
    expect(form.due.map((b: { name: string }) => b.name)).toEqual(["Lift service"]);

    // Entering it from the reminder clears it without bringing the button back.
    await spend(request, auth, { ...bill, paid_on: iso(day(0)) });
    form = await get(request, auth, "/api/expenses/form");
    expect(form.due).toEqual([]);
    expect(form.own).toEqual([]);
  });

  test("a reminder follows its expenses when they are renamed or deleted", async ({ request }) => {
    const { auth } = await owner(request, "rename");
    const due = day(1);
    const paid_on = iso(monthBefore(due));
    const bills = async () => (await get(request, auth, "/api/expenses/form")).due.map((b: { name: string }) => b.name);
    const e = await spend(request, auth, { name: "Watchmen", amount: 900000, paid_on, monthly: true, due_day: due.getDate() });
    expect(await bills()).toEqual(["Watchmen"]);

    const renamed = await request.put(`${BASE}/api/expenses/${e.id}`, { headers: auth, data: { name: "Watchman", amount: 900000, paid_on } });
    expect(renamed.ok()).toBeTruthy();
    expect(await bills()).toEqual(["Watchman"]);
    // One spelling each: typing it differently joins the same name.
    expect((await spend(request, auth, { name: "  watchMAN", amount: 100000, paid_on: iso(monthBefore(day(-40))) })).name).toBe("Watchman");

    for (const x of (await get(request, auth, `/api/insights/months/${paid_on.slice(0, 7)}`)).expenses) {
      await request.delete(`${BASE}/api/expenses/${x.id}`, { headers: auth });
    }
    // An older one is left under the name, so the reminder stays with it.
    expect(await bills()).toEqual(["Watchman"]);
  });

  test("another owner's expenses and bills are out of reach", async ({ request }) => {
    const mine = await owner(request, "mine");
    const theirs = await owner(request, "theirs");
    const due = day(1);
    const e = await spend(request, mine.auth, {
      name: "Security desk", amount: 500000, paid_on: iso(monthBefore(due)), monthly: true, due_day: due.getDate(),
    });
    const bill = (await get(request, mine.auth, "/api/expenses/form")).due[0];

    const tries = await Promise.all([
      request.post(`${BASE}/api/expenses/hide-name`, { headers: theirs.auth, data: { name: "Security desk" } }),
      request.put(`${BASE}/api/expenses/${e.id}`, { headers: theirs.auth, data: { name: "Staff", amount: 1, paid_on: e.paid_on } }),
      request.delete(`${BASE}/api/expenses/${e.id}`, { headers: theirs.auth }),
      request.post(`${BASE}/api/bills/${bill.id}/skip`, { headers: theirs.auth, data: { month: bill.month } }),
      request.delete(`${BASE}/api/bills/${bill.id}`, { headers: theirs.auth }),
    ]);
    expect(tries.map((r) => r.status())).toEqual([404, 404, 404, 404, 404]);
    const form = await get(request, theirs.auth, "/api/expenses/form");
    expect(form.own).not.toContain("Security desk");
    expect(form.due).toEqual([]);
    expect((await get(request, theirs.auth, "/api/insights?months=3")).spending).toEqual([]);

    const still = await get(request, mine.auth, "/api/expenses/form");
    expect(still.due).toHaveLength(1);
    expect(still.own).toContain("Security desk");
  });
});
