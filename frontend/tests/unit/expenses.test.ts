import { test, expect } from "@playwright/test";
import { afterExpenses, billDue, monthLeft } from "../../src/lib/expenses";

const row = (month: string, earned: number, spent: number, count: number) => ({
  month, earned_paise: earned, spent_paise: spent, expense_count: count,
});

test("a bill says when it is due, and when it was", () => {
  expect(billDue({ due_date: "2027-01-20" }, "2027-01-13")).toBe("due 20 Jan");
  expect(billDue({ due_date: "2027-01-20" }, "2027-01-20")).toBe("due today");
  expect(billDue({ due_date: "2027-01-20" }, "2027-02-03")).toBe("was due 20 Jan");
});

test("a month leaves what it earned less what it cost", () => {
  expect(monthLeft(row("2026-12", 26_800_000, 13_650_000, 7))).toBe(13_150_000);
  // A renovation month can go below zero.
  expect(monthLeft(row("2026-11", 9_000_000, 15_800_000, 3))).toBe(-6_800_000);
  // Nothing entered is not "everything left".
  expect(monthLeft(row("2026-10", 25_400_000, 0, 0))).toBeNull();
});

test("the range counts only months with expenses entered", () => {
  expect(afterExpenses([
    row("2026-10", 25_400_000, 0, 0),
    row("2026-11", 28_100_000, 19_920_000, 5),
    row("2026-12", 26_800_000, 13_650_000, 7),
  ])).toEqual({
    earned: 54_900_000, spent: 33_570_000, left: 21_330_000, months: 2, missing: 1,
  });
  expect(afterExpenses([row("2026-10", 25_400_000, 0, 0)])).toMatchObject({ left: 0, months: 0, missing: 1 });
});
