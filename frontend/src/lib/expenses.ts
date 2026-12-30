import type { DueBill, RevenuePoint } from "./api";
import { daysUntil, dueDay } from "./due";

/** "due 20 Jan", "due today" or "was due 20 Jan". */
export function billDue(bill: Pick<DueBill, "due_date">, today: string): string {
  const days = daysUntil(bill.due_date, today);
  if (days === 0) return "due today";
  return `${days < 0 ? "was due" : "due"} ${dueDay(bill.due_date)}`;
}

type Row = Pick<RevenuePoint, "month" | "earned_paise" | "spent_paise" | "expense_count">;

/** What a month left, or null when no expenses were entered: unknown, not all profit. */
export function monthLeft(r: Row): number | null {
  return r.expense_count > 0 ? r.earned_paise - r.spent_paise : null;
}

/**
 * The range's totals, over the months that have expenses entered. A month
 * without any would add its whole rent as profit, so it is left out and the
 * tile says how many months it covers.
 */
export function afterExpenses(rows: Row[]) {
  const counted = rows.filter((r) => r.expense_count > 0);
  const sum = (f: (r: Row) => number) => counted.reduce((s, r) => s + f(r), 0);
  const earned = sum((r) => r.earned_paise);
  const spent = sum((r) => r.spent_paise);
  return { earned, spent, left: earned - spent, months: counted.length, missing: rows.length - counted.length };
}
