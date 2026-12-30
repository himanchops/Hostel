import { test, expect } from "@playwright/test";
import { earnedIncludes, otherMonthLines, paymentMonths } from "../../src/lib/otherMonths";

const none = { late_paise: 0, ahead_paise: 0 };
const nov = { late_paise: 2_500_000, late_from: "2026-11", late_to: "2026-11", ahead_paise: 0 };
const both = {
  late_paise: 800_000, late_from: "2026-10", late_to: "2026-11",
  ahead_paise: 650_000, ahead_from: "2027-01", ahead_to: "2027-01",
};

test("a month's earned says what it holds besides its own rent", () => {
  expect(earnedIncludes(0, none)).toEqual([]);
  // A server older than the page doesn't send the months.
  expect(earnedIncludes(0, undefined)).toEqual([]);
  expect(earnedIncludes(1_400_000, nov)).toEqual(["₹14,000 deposits kept", "₹25,000 rent for Nov"]);
  expect(earnedIncludes(-70_000, both)).toEqual(["−₹700 extra handed back", "₹8,000 rent for Oct–Nov", "₹6,500 rent for Jan"]);
});

test("a payment names its other month, with the amount only when it was part", () => {
  expect(paymentMonths(600_000, undefined)).toEqual([]);
  expect(paymentMonths(2_500_000, nov)).toEqual([{ label: "for Nov", late: true }]);
  expect(paymentMonths(3_000_000, nov)).toEqual([{ label: "₹25,000 for Nov", late: true }]);
  expect(paymentMonths(1_450_000, both)).toEqual([
    { label: "₹8,000 for Oct–Nov", late: true },
    { label: "₹6,500 for Jan", late: false },
  ]);
});

test("the dashboard adds it on top of the month's own rent", () => {
  expect(otherMonthLines(both)).toEqual(["+₹8,000 late rent for Oct–Nov", "+₹6,500 paid ahead for Jan"]);
});
