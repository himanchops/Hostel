import { formatCurrency, type OtherMonths } from "./api";

const SHORT_MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

/** "Nov" or "Oct–Nov", from "2026-10" and "2026-11". */
export function monthRange(from?: string, to?: string): string {
  const short = (m: string) => SHORT_MONTHS[Number(m.slice(5, 7)) - 1];
  if (!from) return "";
  return !to || to === from ? short(from) : `${short(from)}–${short(to)}`;
}

/** The dashboard's lines: rent that came in this month on top of its own. None when there was none. */
export function otherMonthLines(o: OtherMonths): string[] {
  return [
    o.late_paise > 0 ? `+${formatCurrency(o.late_paise)} late rent for ${monthRange(o.late_from, o.late_to)}` : "",
    o.ahead_paise > 0 ? `+${formatCurrency(o.ahead_paise)} paid ahead for ${monthRange(o.ahead_from, o.ahead_to)}` : "",
  ].filter(Boolean);
}

/**
 * What a month's Earned holds besides its own rent: "₹6,700 deposits kept",
 * "₹7,000 rent for Nov". Empty for a plain month, which then needs no note.
 * `o` can be missing: the page deploys before the server does, and the old
 * server doesn't send it.
 */
export function earnedIncludes(kept: number, o: OtherMonths = { late_paise: 0, ahead_paise: 0 }): string[] {
  return [
    kept > 0 ? `${formatCurrency(kept)} deposits kept` : "",
    kept < 0 ? `−${formatCurrency(-kept)} extra handed back` : "",
    o.late_paise > 0 ? `${formatCurrency(o.late_paise)} rent for ${monthRange(o.late_from, o.late_to)}` : "",
    o.ahead_paise > 0 ? `${formatCurrency(o.ahead_paise)} rent for ${monthRange(o.ahead_from, o.ahead_to)}` : "",
  ].filter(Boolean);
}

/**
 * A payment's tags: "for Nov" when all of it was, "₹5,000 for Nov" when part
 * was and the rest paid the month it arrived in.
 */
export function paymentMonths(amount: number, o?: OtherMonths): { label: string; late: boolean }[] {
  if (!o) return [];
  const tag = (paise: number, from: string | undefined, to: string | undefined, late: boolean) =>
    paise > 0 ? [{ label: `${paise < amount ? `${formatCurrency(paise)} ` : ""}for ${monthRange(from, to)}`, late }] : [];
  return [
    ...tag(o.late_paise, o.late_from, o.late_to, true),
    ...tag(o.ahead_paise, o.ahead_from, o.ahead_to, false),
  ];
}
