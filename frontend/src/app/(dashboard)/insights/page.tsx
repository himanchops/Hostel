"use client";

import { Fragment, useCallback, useEffect, useRef, useState } from "react";
import Link from "next/link";
import { useAuth } from "@/contexts/auth";
import {
  dashboardApi, expensesApi, insightsApi, formatCurrency,
  type DueBill, type Expense, type InsightsData, type MoneyEntry, type MoneyEntryKind, type MonthDetail,
  type RevenuePoint, type RoomInsight, type SpendLine,
} from "@/lib/api";
import { afterExpenses, monthLeft } from "@/lib/expenses";
import { earnedIncludes, paymentMonths } from "@/lib/otherMonths";
import { payMethodLabel } from "@/lib/payMethod";
import { reportError } from "@/lib/reportError";
import { BillReminders } from "@/components/BillReminders";
import { ExpenseSheet } from "@/components/ExpenseSheet";
import {
  Badge, Banner, Button, Card, ChevronIcon, Collapsible, EmptyState,
  InfoTip, Meter, PageHeader, PageLoader, SegmentedControl, TOUCH_LINK, TOUCH_TARGET,
  type BadgeTone,
} from "@/components/ui";

/** 1m is "this month so far": the tiles then answer the bank-statement question directly. */
const RANGES = [1, 3, 6, 12] as const;
const RANGE_KEY = "insights:months";

/**
 * Three questions about the same money (backend money.go). Rent measures each
 * month's rent against how much of it has been paid, whenever the money came
 * (rentmonths.go); All money is what the month earned, by the day it came:
 * rent for whichever month, plus deposits kept at move-out. After expenses
 * starts from that same Earned and takes off what the hostel cost
 * (expenses.go). A deposit still held is owed back, so it is in neither.
 * What reached the bank and the cash drawer is All money's second tile.
 * The owner switches between them, so the page remembers the last one on
 * this device.
 */
const VIEWS = ["rent", "money", "expenses"] as const;
type View = (typeof VIEWS)[number];
const isView = (v: string | null): v is View => (VIEWS as readonly (string | null)[]).includes(v);
/**
 * What each view counts, always on screen under the buttons. December's rent
 * and the money that came in during December are different figures, and
 * nothing said so (owner, Dec 2026). One line each. All money and After
 * expenses share one Earned, because two totals for a month read as a mistake.
 */
const VIEW_LINE: Record<View, string> = {
  rent: "Rent for each month, whenever it was paid.",
  money: "What you earned: all rent that came in, plus deposits you kept.",
  expenses: "What you earned, minus what you spent.",
};
const VIEW_KEY = "insights:view";

/**
 * Which lines of a month each view lists, so the lines add up to its row. The
 * Rent view's come from `rent_entries` (what paid the month's rent), All
 * money's from `entries` (what arrived in the month). Deposits taken and given
 * back are listed there too, in grey and never added up: they are on the bank
 * statement, but they aren't the owner's.
 */
const VIEW_KINDS: Record<Exclude<View, "expenses">, MoneyEntryKind[]> = {
  rent: ["rent", "deposit_to_rent", "waived"],
  money: ["rent", "advance_returned", "deposit_kept", "extra_returned", "deposit", "returned"],
};

/** `uncounted` lines are listed in grey and left out of the total. */
const KIND: Record<MoneyEntryKind, { label: string; tone: BadgeTone; out: boolean; uncounted?: boolean }> = {
  rent: { label: "Rent", tone: "success", out: false },
  deposit: { label: "New deposit", tone: "neutral", out: false, uncounted: true },
  returned: { label: "Deposit returned", tone: "neutral", out: true, uncounted: true },
  deposit_kept: { label: "Deposit kept", tone: "info", out: false },
  extra_returned: { label: "Extra handed back", tone: "warning", out: true },
  deposit_to_rent: { label: "Paid from deposit", tone: "neutral", out: false },
  advance_returned: { label: "Rent refunded", tone: "warning", out: true },
  // No money moved. It is already out of the month's Expected figure
  // (migration 017).
  waived: { label: "Let go", tone: "neutral", out: false, uncounted: true },
};

// Spelled out rather than left to toLocaleString, whose en-IN short September
// is "Sept" in one runtime and "Sep" in the next.
const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

const LONG_MONTHS = [
  "January", "February", "March", "April", "May", "June",
  "July", "August", "September", "October", "November", "December",
];

function monthName(month: string): string {
  const [y, m] = month.split("-").map(Number);
  return `${MONTHS[m - 1]} ${y}`;
}

/** "Jan" or "Jan–Feb": the months rent was paid ahead for, after `month`. */
function monthSpan(month: string, until: string): string {
  const [y, m] = month.split("-").map(Number);
  const next = `${m === 12 ? y + 1 : y}-${String(m === 12 ? 1 : m + 1).padStart(2, "0")}`;
  const short = (k: string) => MONTHS[Number(k.slice(5, 7)) - 1];
  return !until || until <= next ? short(next) : `${short(next)}–${short(until)}`;
}

function dayName(date: string): string {
  const [, m, d] = date.split("-").map(Number);
  return `${d} ${MONTHS[m - 1]}`;
}

/** Nothing billed and no money moved; under After expenses, nothing earned or spent. */
function isEmpty(r: RevenuePoint, view: View): boolean {
  if (view === "expenses") return r.earned_paise === 0 && r.expense_count === 0;
  return r.expected_paise === 0 && r.rent_paid_paise === 0 && r.deposits_in_paise === 0
    && r.returned_paise === 0 && r.deposit_to_rent_paise === 0 && r.advance_returned_paise === 0;
}

/** −₹2,000 for money going out. formatCurrency puts the sign after the ₹. */
function signed(paise: number): string {
  return paise < 0 ? `−${formatCurrency(-paise)}` : formatCurrency(paise);
}

export default function InsightsPage() {
  const { token } = useAuth();
  const [months, setMonthsState] = useState<number>(12);
  const [view, setViewState] = useState<View>("rent");
  const [data, setData] = useState<InsightsData | null>(null);
  const [owedNow, setOwedNow] = useState<{ paise: number; open: number; owing: number } | null>(null);
  const [bedsNow, setBedsNow] = useState<{ occupied: number; total: number } | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  // Nothing loads until the saved range has been read. Loading the default
  // first and the saved one second raced: whichever answer landed last won,
  // so "1m" could sit pressed above twelve months of figures.
  const [prefsRead, setPrefsRead] = useState(false);
  const [due, setDue] = useState<DueBill[]>([]);
  // The expense form: adding, answering a reminder, or correcting one.
  const [sheet, setSheet] = useState<{ expense?: Expense; bill?: DueBill } | null>(null);
  // Counts saves, so an open month reads its lines again.
  const [saves, setSaves] = useState(0);
  // Every load takes a number. An answer that comes back after a newer load
  // started is dropped, which also covers tapping 12m then 1m in quick succession.
  const latest = useRef(0);

  // Read after mount, never during render: the server has no localStorage, and
  // a first render that disagreed with it would not hydrate. A private window
  // or blocked storage simply keeps the default.
  useEffect(() => {
    try {
      const saved = localStorage.getItem(VIEW_KEY);
      // The dashboard's reminder links to ?view=expenses. That is one visit,
      // not a change of what this device remembers.
      const asked = new URLSearchParams(window.location.search).get("view");
      if (isView(asked)) setViewState(asked);
      else if (isView(saved)) setViewState(saved);
      const range = Number(localStorage.getItem(RANGE_KEY));
      if ((RANGES as readonly number[]).includes(range)) setMonthsState(range);
    } catch {
      /* storage unavailable: the defaults stand */
    }
    setPrefsRead(true);
  }, []);

  const setMonths = (m: number) => {
    setMonthsState(m);
    try {
      localStorage.setItem(RANGE_KEY, String(m));
    } catch {
      /* not remembered on this device */
    }
  };

  const setView = (v: View) => {
    setViewState(v);
    try {
      localStorage.setItem(VIEW_KEY, v);
    } catch {
      /* not remembered on this device, which is all that is lost */
    }
  };

  const load = useCallback(
    async (m: number) => {
      if (!token) return;
      const mine = ++latest.current;
      setLoading(true);
      setError(null);
      try {
        // "Still owed" and beds full today are the dashboard's own figures,
        // fetched rather than recomputed, so the two screens cannot disagree.
        const [insights, dashboard] = await Promise.all([
          insightsApi.get(token, m),
          dashboardApi.get(token),
        ]);
        if (mine !== latest.current) return;
        setData(insights);
        setOwedNow({
          paise: dashboard.revenue.overdue_amount,
          open: dashboard.revenue.stays_open,
          owing: dashboard.revenue.stays_owing,
        });
        setBedsNow({ occupied: dashboard.occupancy.occupied_beds, total: dashboard.occupancy.total_beds });
      } catch (e) {
        if (mine !== latest.current) return;
        // Never swallow it — an insights page that silently renders zeros is
        // worse than one that says it could not load.
        setError(e instanceof Error ? e.message : "Could not load insights");
      } finally {
        if (mine === latest.current) setLoading(false);
      }
    },
    [token],
  );

  useEffect(() => {
    if (prefsRead) load(months);
  }, [load, months, prefsRead]);

  // The monthly bills waiting, for the one view that shows them.
  useEffect(() => {
    if (!token || view !== "expenses") return;
    let gone = false;
    expensesApi.form(token)
      .then((f) => { if (!gone) setDue(f.due); })
      .catch((e) => { if (!gone) setError(e instanceof Error ? e.message : "Could not load your monthly bills"); });
    return () => { gone = true; };
  }, [token, view, saves]);

  const expensesChanged = () => {
    setSaves((n) => n + 1);
    load(months);
  };

  // Months before the first tenant ever arrived are dropped: twelve rows with
  // a hostel that opened in August would be nine rows of "—". A quiet month
  // after that stays, because a month with no money is itself the news.
  const allMonths = data?.revenue ?? [];
  const firstActive = allMonths.findIndex((r) => !isEmpty(r, view));
  const revenue = firstActive === -1 ? [] : allMonths.slice(firstActive);
  const sum = (f: (r: RevenuePoint) => number) => revenue.reduce((s, r) => s + f(r), 0);
  const totalCollected = sum((r) => r.collected_paise);
  const keptTotal = sum((r) => r.kept_paise);

  const after = afterExpenses(revenue);
  const spending = data?.spending ?? [];
  const topCost = spending[0];

  const rooms = [...(data?.rooms ?? [])].sort((a, b) => b.percentage - a.percentage);
  const hasRooms = rooms.length > 0;
  // Surfaced in the collapsed summary: a room that earned nothing all window is
  // the finding most worth opening the panel for.
  const neverLet = rooms.filter((r) => r.total_beds > 0 && r.occupied_nights === 0).length;
  // This month's occupancy averaged over its nights: a bed taken for half
  // the month counts half. Today's count leads, because "61%" alone read as a
  // mistake next to the dashboard's "65% full today". This month whatever the
  // range, and named, so it never reads as the range's average: a year's
  // average beside today's count compares two different questions.
  const thisMonth = data?.occupancy.at(-1);
  const billed = data?.rent_billed_paise ?? 0;
  const paidShare = billed > 0 ? ((data?.rent_paid_paise ?? 0) / billed) * 100 : null;
  // Rent already paid for months to come belongs to no row yet; the month
  // under way says so in a line of its own.
  const ahead = data && data.ahead_paise > 0
    ? { paise: data.ahead_paise, until: data.ahead_until ?? "" }
    : null;
  // The whole of each month, rent days still to come included, beside what
  // has fallen due by today. Expected was once only the second, which on the
  // 3rd read ₹10,000 for a month worth ten times that.
  const expectedTotal = sum((r) => r.expected_paise);
  const stillToCome = revenue.some((r) => r.expected_paise > r.due_paise);

  return (
    <div className="p-4 sm:p-6 lg:p-8">
      <PageHeader
        title="Insights"
        subtitle={
          revenue.length > 0
            ? `${monthName(revenue[0].month)} to ${monthName(revenue[revenue.length - 1].month)}`
            : "How the building has been doing"
        }
        actions={
          <SegmentedControl
            ariaLabel="Time range"
            value={months}
            onChange={setMonths}
            options={RANGES.map((r) => ({ value: r as number, label: `${r}m` }))}
          />
        }
      />

      {error && (
        <Banner tone="danger" className="mb-6">
          {error}{" "}
          <button onClick={() => load(months)} className={`${TOUCH_TARGET} font-medium underline`}>
            Retry
          </button>
        </Banner>
      )}

      {loading && !data && <PageLoader />}

      {data && (
        <>
          <div className="flex flex-wrap items-center justify-between gap-3">
            <SegmentedControl
              ariaLabel="What to count"
              value={view}
              onChange={setView}
              options={[
                { value: "rent" as View, label: "Rent" },
                { value: "money" as View, label: "All money" },
                { value: "expenses" as View, label: "After expenses" },
              ]}
            />
            {view === "expenses" && <Button size="sm" onClick={() => setSheet({})}>Add expense</Button>}
          </div>
          <p className="mb-4 mt-2 px-1 text-sm text-stone-600">{VIEW_LINE[view]}</p>

          {view === "expenses" && token && (
            <BillReminders bills={due} token={token} onEnter={(bill) => setSheet({ bill })} onChanged={expensesChanged} />
          )}

          <div className="mb-4 grid gap-3 sm:grid-cols-3">
            {view === "rent" ? (
              <>
                {/* The % is paid against rent due stay by stay, not pooled:
                    pooled, one tenant's advance made up for another's debt,
                    and "99% collected" sat beside ₹6,000 still owed
                    (rentLedger.paidShare). */}
                <Tile
                  label="Rent paid"
                  value={formatCurrency(totalCollected)}
                  // Short on purpose: the page's subtitle already names the months.
                  note={expectedTotal > 0 ? `of ${formatCurrency(expectedTotal)} expected` : "nothing expected in this range"}
                  detail={paidShare !== null
                    ? `${stillToCome ? `${formatCurrency(billed)} due so far · ` : ""}${Math.floor(paidShare)}% paid`
                    : expectedTotal > 0 ? "nothing due yet" : undefined}
                />
                <Tile
                  label="Still owed now"
                  value={owedNow === null ? "—" : formatCurrency(owedNow.paise)}
                  note={[
                    owedNow?.owing ? `${owedNow.owing} of ${owedNow.open} tenants owe · chase\u00a0them\u00a0→` : "",
                    owedNow && !owedNow.paise ? "nobody is behind" : "",
                  ].filter(Boolean).join(" · ") || undefined}
                  href={owedNow?.paise ? "/payments" : undefined}
                />
                <Tile
                  label="Occupied today"
                  value={bedsNow && bedsNow.total > 0 ? `${bedsNow.occupied} of ${bedsNow.total}` : "—"}
                  note={[
                    bedsNow && bedsNow.total > 0 ? `${((bedsNow.occupied / bedsNow.total) * 100).toFixed(0)}% today` : "",
                    thisMonth ? `${thisMonth.percentage.toFixed(0)}% over ${LONG_MONTHS[Number(thisMonth.month.slice(5, 7)) - 1]} so far` : "",
                  ].filter(Boolean).join(" · ") || undefined}
                />
              </>
            ) : view === "expenses" ? (
              <>
                <Tile
                  label="Left after expenses"
                  value={after.months > 0 ? signed(after.left) : "—"}
                  valueClassName={after.left < 0 ? "text-overdue-700" : undefined}
                  note={
                    after.months === 0 ? "add what you spend to see this"
                    : after.missing > 0 ? `${after.months} ${after.months === 1 ? "month" : "months"} with expenses entered`
                    : undefined
                  }
                />
                <Tile
                  label="Earned"
                  value={after.months > 0 ? signed(after.earned) : "—"}
                  note={after.missing > 0 && after.months > 0 ? `only the ${after.months === 1 ? "month" : `${after.months} months`} with expenses entered` : undefined}
                />
                <Tile
                  label="Spent"
                  value={formatCurrency(after.spent)}
                  note={topCost ? `most on ${topCost.name}, ${formatCurrency(topCost.amount_paise)}` : undefined}
                />
              </>
            ) : (
              <>
                {/* The same Earned as After expenses, always. */}
                <Tile
                  label="Earned"
                  value={signed(sum((r) => r.earned_paise))}
                  note={`${signed(sum((r) => r.earned_paise - r.kept_paise))} rent${keptNote(keptTotal)}`}
                />
                {/* For checking against the bank, which knows nothing of
                    whose money a deposit is. */}
                <Tile
                  label="Came into bank and cash"
                  value={signed(sum((r) => r.net_in_paise))}
                  note={cameInNote(sum((r) => r.rent_paid_paise), sum((r) => r.deposits_in_paise), sum((r) => r.returned_paise))}
                />
                <Tile
                  label="Deposits you hold now"
                  value={formatCurrency(data.deposits_held_paise)}
                  note={depositsNote(months, sum((r) => r.deposits_in_paise), sum((r) => r.deposit_returned_paise), keptTotal)}
                />
              </>
            )}
          </div>

          <Card padding="none" className="mb-4 min-w-0">
            {revenue.length === 0 ? (
              <EmptyState
                title={view === "expenses" ? "Nothing here yet" : "Nothing billed yet"}
                message={view === "expenses"
                  ? "Add what the hostel costs, and each month shows what is left after it."
                  : "Once a tenant is placed in a bed, each month's rent and money shows up here."}
              />
            ) : (
              token && (
                <MonthTable
                  rows={[...revenue].reverse()} view={view} token={token} ahead={ahead}
                  saves={saves} onExpense={(expense) => setSheet({ expense })}
                />
              )
            )}
          </Card>

          {view === "expenses" ? (
            spending.length > 0 && <WhereItWent lines={spending} />
          ) : (
          <Collapsible
            title="By room"
            defaultOpen={false}
            summary={
              hasRooms
                ? `${rooms.length} rooms${neverLet > 0 ? ` · ${neverLet} never let` : ""}`
                : undefined
            }
          >
            {!hasRooms ? (
              <EmptyState
                title="No rooms yet"
                message="Add a site with rooms and beds, and this table fills in."
                action={
                  <Link href="/sites">
                    <Button size="sm">Go to Sites</Button>
                  </Link>
                }
              />
            ) : (
              <div className="-mx-4 overflow-x-auto">
                <table className="w-full min-w-[480px] text-sm">
                  <thead>
                    <tr className="border-b border-stone-100 text-left text-[11px] uppercase tracking-wide text-stone-400">
                      <th className="px-4 py-2 font-medium">Room</th>
                      <th className="px-4 py-2 font-medium">Occupied</th>
                      <th className="px-4 py-2 font-medium">
                        <span className="inline-flex items-center gap-0.5">
                          Occupancy
                          <InfoTip label="About occupancy" title="Occupancy">
                            <p>How full the room was across these months, counting every night.</p>
                            <p className="mt-1.5">50% means that on an average night, half its beds were taken.</p>
                          </InfoTip>
                        </span>
                      </th>
                      <th className="px-4 py-2 text-right font-medium">Rent paid</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rooms.map((r) => (
                      <RoomRow key={r.room_id} room={r} />
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </Collapsible>
          )}
        </>
      )}

      {sheet && token && (
        <ExpenseSheet
          token={token} expense={sheet.expense} bill={sheet.bill}
          onClose={() => setSheet(null)} onSaved={expensesChanged}
        />
      )}
    </div>
  );
}

/** The range's expenses by what they were for, biggest first. */
function WhereItWent({ lines }: { lines: SpendLine[] }) {
  const total = lines.reduce((s, l) => s + l.amount_paise, 0);
  return (
    <Collapsible title="Where it went" summary={`${formatCurrency(total)} spent`}>
      <ul className="divide-y divide-stone-100">
        {lines.map((l) => {
          const share = (l.amount_paise / total) * 100;
          return (
            <li key={l.name} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-4 gap-y-1.5 py-2.5 text-sm sm:grid-cols-[minmax(0,1fr)_10rem_7rem]">
              <span className="min-w-0 truncate font-medium text-stone-800">
                {l.name}
                {l.count > 1 && <span className="ml-1.5 text-xs font-normal text-stone-400">×{l.count}</span>}
              </span>
              <span className="text-right font-medium tabular-nums text-stone-800 sm:order-last">{formatCurrency(l.amount_paise)}</span>
              <span className="col-span-2 flex items-center gap-2 sm:col-span-1">
                <Meter percent={share} tone="indigo" />
                <span className="w-9 shrink-0 text-right text-xs tabular-nums text-stone-400">{share < 1 ? "<1" : share.toFixed(0)}%</span>
              </span>
            </li>
          );
        })}
      </ul>
    </Collapsible>
  );
}

/** `detail` is a second line under `note`, for a figure that answers a second question. */
function Tile({ label, value, note, detail, href, valueClassName }: {
  label: string; value: string; note?: string; detail?: string; href?: string; valueClassName?: string;
}) {
  const body = (
    <Card className="h-full">
      <p className="text-[13px] text-stone-500">{label}</p>
      <p className={`mt-1 text-2xl font-bold tabular-nums ${valueClassName ?? "text-stone-900"}`}>{value}</p>
      {note && <p className="mt-1 text-xs text-stone-400">{note}</p>}
      {detail && <p className="mt-0.5 text-xs text-stone-400">{detail}</p>}
    </Card>
  );
  return href ? (
    <Link href={href} className="block h-full transition duration-150 ease-out hover:opacity-80">{body}</Link>
  ) : body;
}

/**
 * One row per month, newest first. A table rather than a chart because every
 * figure here is read, not compared by eye — and a chart on a touch screen
 * hides its numbers behind a hover the iPad does not have.
 */
/** `rows` are newest first, so rows[0] is the month under way; `ahead` is rent already paid for months after it. */
function MonthTable({ rows, view, token, ahead, saves, onExpense }: {
  rows: RevenuePoint[]; view: View; token: string; ahead: { paise: number; until: string } | null;
  /** Goes up when an expense is saved: the lines already read are out of date. */
  saves: number;
  onExpense: (expense: Expense) => void;
}) {
  const [open, setOpen] = useState<string | null>(null);
  const [details, setDetails] = useState<Record<string, MonthDetail | "loading" | { error: string }>>({});

  // A save puts every month's lines out of date. The open month reads its own
  // again, keeping the old ones up until then; the rest ask when next opened.
  const seen = useRef(saves);
  useEffect(() => {
    if (seen.current === saves) return;
    seen.current = saves;
    const refresh = async () => {
      setDetails((d) => (open && d[open] ? { [open]: d[open] } : {}));
      if (!open) return;
      let next: MonthDetail | { error: string };
      try {
        next = await insightsApi.month(token, open);
      } catch (e) {
        reportError(e, { where: "insights month detail" });
        next = { error: e instanceof Error ? e.message : "Could not load this month" };
      }
      setDetails((d) => ({ ...d, [open]: next }));
    };
    refresh();
  }, [saves, open, token]);

  const toggle = async (month: string) => {
    if (open === month) {
      setOpen(null);
      return;
    }
    setOpen(month);
    if (details[month] && details[month] !== "loading" && !("error" in (details[month] as object))) return;
    setDetails((d) => ({ ...d, [month]: "loading" }));
    try {
      const detail = await insightsApi.month(token, month);
      setDetails((d) => ({ ...d, [month]: detail }));
    } catch (e) {
      reportError(e, { where: "insights month detail" });
      setDetails((d) => ({ ...d, [month]: { error: e instanceof Error ? e.message : "Could not load this month" } }));
    }
  };

  const cols = view === "rent" ? 3 : view === "expenses" ? 4 : 2;
  const th = "px-3 py-2 text-right font-medium first:pl-4 first:text-left last:pr-4";
  const td = "px-3 py-3 text-right tabular-nums first:pl-4 first:text-left last:pr-4";
  // On a phone what was earned and spent folds into a line under what was
  // left. Scrolling sideways would hide the one column that matters.
  const part = "hidden sm:table-cell";

  return (
    <div className="overflow-x-auto">
      <table className="w-full text-sm">
        <thead>
          <tr className="border-b border-stone-100 text-[11px] uppercase tracking-wide text-stone-400">
            <th className={th}>Month</th>
            {view === "rent" ? (
              <>
                <th className={th}>Expected</th>
                <th className={`${th} w-[45%]`}>Paid</th>
              </>
            ) : view === "expenses" ? (
              <>
                <th className={`${th} ${part}`}>Earned</th>
                <th className={`${th} ${part}`}>Spent</th>
                <th className={th}>Left</th>
              </>
            ) : (
              <th className={th}>Earned</th>
            )}
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => {
            const isOpen = open === r.month;
            // No % while rent days are still to come: the tile already says
            // "₹X of ₹Y expected", and its % is of rent due. Two percentages
            // for the same month once read 0% in one place and 60% in the other.
            const underWay = r.due_paise !== r.expected_paise;
            const pct = r.expected_paise > 0 && !underWay ? (r.collected_paise / r.expected_paise) * 100 : null;
            return (
              <Fragment key={r.month}>
                <tr
                  id={`month-${r.month}`}
                  onClick={() => toggle(r.month)}
                  className="cursor-pointer border-b border-stone-50 transition duration-150 ease-out hover:bg-stone-50"
                >
                  <td className={td}>
                    <button
                      type="button"
                      aria-expanded={isOpen}
                      onClick={(e) => { e.stopPropagation(); toggle(r.month); }}
                      className={`${TOUCH_TARGET} inline-flex items-center gap-1.5 whitespace-nowrap font-medium text-stone-800`}
                    >
                      <ChevronIcon className={`h-3.5 w-3.5 text-stone-400 transition duration-150 ease-out ${isOpen ? "rotate-90" : ""}`} />
                      {monthName(r.month)}
                    </button>
                  </td>
                  {view === "rent" ? (
                    <>
                      <td className={`${td} text-stone-500`}>
                        {r.expected_paise ? formatCurrency(r.expected_paise) : "—"}
                        {/* This month only: the whole month is expected, and
                            this much of it has fallen due by today. */}
                        {underWay && (
                          <span className="block whitespace-nowrap text-[11px] text-stone-400">{formatCurrency(Math.max(0, r.due_paise))} due so far</span>
                        )}
                        {/* Already out of Expected; said once, small, so the
                            figure explains itself without a column. */}
                        {r.waived_paise > 0 && (
                          <span className="block text-[11px] text-stone-400">{signed(-r.waived_paise)} let go</span>
                        )}
                      </td>
                      <td className={td}>
                        <span className="font-medium text-stone-800">{formatCurrency(r.collected_paise)}</span>
                        {pct !== null && <span className="ml-1.5 text-xs text-stone-400">{pct.toFixed(0)}%</span>}
                        {/* Said on the row, small: a month that ended short
                            still reads as short until it is paid. */}
                        {pct !== null && r.expected_paise > r.collected_paise && (
                          <span className="block text-[11px] text-stone-400">{formatCurrency(r.expected_paise - r.collected_paise)} still owed</span>
                        )}
                        {i === 0 && ahead && (
                          <span className="block text-[11px] text-stone-400">
                            +{formatCurrency(ahead.paise)} paid ahead for{"\u00a0"}{monthSpan(r.month, ahead.until)}
                          </span>
                        )}
                        {pct !== null && (
                          <span className="ml-auto mt-1.5 block w-full max-w-40 sm:inline-block sm:align-middle">
                            <Meter percent={pct} tone={pct >= 95 ? "emerald" : pct >= 60 ? "indigo" : "amber"} />
                          </span>
                        )}
                      </td>
                    </>
                  ) : view === "expenses" ? (
                    <ExpenseCells row={r} td={td} part={part} />
                  ) : (
                    <EarnedCell row={r} td={td} />
                  )}
                </tr>
                {isOpen && (
                  <tr className="border-b border-stone-100 bg-stone-50/60">
                    <td colSpan={cols} className="px-4 py-3">
                      <MonthLines detail={details[r.month]} view={view} row={r} onExpense={onExpense} onClose={() => {
                        // Closed from the foot of a long list: bring the month
                        // back on screen, or the owner is left mid-table.
                        setOpen(null);
                        requestAnimationFrame(() =>
                          document.getElementById(`month-${r.month}`)?.scrollIntoView({ block: "nearest" }));
                      }} />
                    </td>
                  </tr>
                )}
              </Fragment>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

/** " + ₹14,000 deposits kept", or what was handed back beyond the deposit. Empty when neither. */
function keptNote(kept: number): string {
  if (kept === 0) return "";
  return kept > 0 ? ` + ${formatCurrency(kept)} deposits kept` : ` − ${formatCurrency(-kept)} extra handed back`;
}

/** The sum behind "Came into bank and cash": "₹1,06,800 rent + ₹3,000 new deposits − ₹3,300 given back". */
function cameInNote(rent: number, deposits: number, back: number): string {
  return `${formatCurrency(rent)} rent`
    + (deposits ? ` + ${formatCurrency(deposits)} new deposits` : "")
    + (back ? ` − ${formatCurrency(back)} given back` : "");
}

/**
 * The one place that says what happened to deposits: new ones raise what is
 * held; ones given back and ones kept lower it.
 */
function depositsNote(months: number, added: number, back: number, kept: number): string {
  const parts = [
    added > 0 ? `${formatCurrency(added)} new` : "",
    back > 0 ? `${formatCurrency(back)} given back` : "",
    kept > 0 ? `${formatCurrency(kept)} kept` : "",
  ].filter(Boolean);
  const range = months === 1 ? "This month" : `These ${months} months`;
  return parts.length ? `${range}: ${parts.join(" · ")}` : "owed back when people leave";
}

/** What the month earned, and under it anything in there besides its own rent. */
function EarnedCell({ row: r, td }: { row: RevenuePoint; td: string }) {
  const parts = earnedIncludes(r.kept_paise, r.other_months);
  return (
    <td className={td}>
      <span className={`font-medium ${r.earned_paise < 0 ? "text-overdue-700" : "text-stone-800"}`}>{signed(r.earned_paise)}</span>
      {parts.length > 0 && (
        <span className="block text-[11px] text-stone-400">
          {/* Breaks between the parts, never inside one. */}
          {parts.map((p, i) => (
            <Fragment key={p}>
              <span className="whitespace-nowrap">{i === 0 ? "incl. " : ""}{p}{i < parts.length - 1 ? "," : ""}</span>{" "}
            </Fragment>
          ))}
        </span>
      )}
    </td>
  );
}

/**
 * What the month earned, cost and left. A month with nothing entered says so:
 * "₹0 spent" beside its rent would read as a month of pure profit.
 */
function ExpenseCells({ row: r, td, part }: { row: RevenuePoint; td: string; part: string }) {
  const left = monthLeft(r);
  return (
    <>
      <td className={`${td} ${part} text-stone-600`}>{r.earned_paise ? signed(r.earned_paise) : "—"}</td>
      <td className={`${td} ${part} text-stone-600`}>{r.spent_paise ? signed(-r.spent_paise) : "—"}</td>
      <td className={td}>
        {left === null ? (
          <span className="text-xs text-stone-400">no expenses entered</span>
        ) : (
          <span className={`font-medium ${left < 0 ? "text-overdue-700" : "text-stone-800"}`}>{signed(left)}</span>
        )}
        <span className="block text-[11px] font-normal text-stone-400 sm:hidden">
          {signed(r.earned_paise)} earned{left !== null && ` · ${formatCurrency(r.spent_paise)} spent`}
        </span>
      </td>
    </>
  );
}

/** Lines shown before "Show all": a month of 45 rent payments is a page of its own. */
const LINES_SHOWN = 10;

function MonthLines({
  detail, view, row, onClose, onExpense,
}: {
  detail: MonthDetail | "loading" | { error: string } | undefined;
  view: View;
  row: RevenuePoint;
  onClose: () => void;
  onExpense: (expense: Expense) => void;
}) {
  const [all, setAll] = useState(false);
  if (!detail || detail === "loading") return <p className="text-sm text-stone-400">Loading {monthName(row.month)}…</p>;
  if ("error" in detail) return <p className="text-sm text-red-600">{detail.error}</p>;

  if (view === "expenses") {
    return <ExpenseLines row={row} expenses={detail.expenses} onExpense={onExpense} onClose={onClose} />;
  }

  const kinds = VIEW_KINDS[view];
  const lines = (view === "rent" ? detail.rent_entries : detail.entries).filter((e) => kinds.includes(e.kind));
  if (lines.length === 0) {
    return (
      <p className="text-sm text-stone-400">
        {view === "rent" ? `None of ${monthName(row.month)}'s rent paid yet.` : `Nothing came in or went out in ${monthName(row.month)}.`}
      </p>
    );
  }
  const value = (e: MoneyEntry) => (KIND[e.kind].uncounted ? 0 : KIND[e.kind].out ? -e.amount_paise : e.amount_paise);
  const total = lines.reduce((s, e) => s + value(e), 0);

  // Newest first, whatever the kind: the order a bank statement is read in.
  // Grouping deposits and refunds ahead of rent was tried and read as out of
  // order; the totals strip above already says how many of each there are.
  const ordered = lines;
  const shown = all ? ordered : ordered.slice(0, LINES_SHOWN);

  return (
    <div>
      {/* The month's figure, already split by kind, before any line is read. */}
      <div className="mb-2 flex flex-wrap gap-x-4 gap-y-1 text-xs text-stone-500">
        {kinds.map((k) => {
          const of = lines.filter((e) => e.kind === k);
          if (of.length === 0) return null;
          const sum = KIND[k].uncounted
            ? of.reduce((s, e) => s + e.amount_paise, 0)
            : of.reduce((s, e) => s + value(e), 0);
          return (
            <span key={k} className="tabular-nums">
              {KIND[k].label} <span className="text-stone-400">×{of.length}</span>{" "}
              <span className={KIND[k].uncounted ? "text-stone-400" : "font-medium text-stone-700"}>{signed(sum)}</span>
              {view === "money" && KIND[k].uncounted && <span className="text-stone-400"> not counted</span>}
            </span>
          );
        })}
      </div>
      <ul className="divide-y divide-stone-100">
        {shown.map((e, i) => (
          <MoneyLine key={`${e.stay_id}-${e.kind}-${e.date}-${i}`} entry={e} month={view === "rent" ? row.month : undefined} />
        ))}
      </ul>
      {ordered.length > LINES_SHOWN && (
        <Button size="sm" variant="secondary" className="mt-2" onClick={() => setAll((v) => !v)}>
          {all ? "Show fewer" : `Show all ${ordered.length} lines`}
        </Button>
      )}
      <div className="mt-2 flex items-center justify-between border-t border-stone-200 pt-2 text-xs text-stone-500">
        <button type="button" onClick={onClose} className={`${TOUCH_TARGET} font-medium text-indigo-600`}>
          Close {monthName(row.month)}
        </button>
        <span className="tabular-nums">
          {view === "rent" ? "Paid" : "Earned"}: <span className="font-semibold text-stone-800">{signed(total)}</span>
        </span>
      </div>
    </div>
  );
}

/** A month under After expenses: where its earnings came from, then every expense, a tap from its form. */
function ExpenseLines({ row, expenses, onExpense, onClose }: {
  row: RevenuePoint; expenses: Expense[]; onExpense: (expense: Expense) => void; onClose: () => void;
}) {
  const left = monthLeft(row);
  return (
    <div>
      <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-stone-500">
        <span className="tabular-nums">
          Rent in <span className="font-medium text-stone-700">{signed(row.earned_paise - row.kept_paise)}</span>
        </span>
        {row.kept_paise !== 0 && (
          <span className="tabular-nums">
            {row.kept_paise > 0 ? "Deposits kept" : "Extra handed back"}{" "}
            <span className="font-medium text-stone-700">{signed(row.kept_paise)}</span>
          </span>
        )}
      </div>
      {expenses.length === 0 ? (
        <p className="mt-2 text-sm text-stone-400">No expenses entered for {monthName(row.month)}.</p>
      ) : (
        <div className="mt-3">
          <p className="flex justify-between text-xs font-medium text-stone-500">
            <span>Spent</span>
            <span className="tabular-nums">{formatCurrency(row.spent_paise)}</span>
          </p>
          <ul className="divide-y divide-stone-100">
            {expenses.map((e) => (
              <li key={e.id}>
                <button
                  type="button"
                  onClick={() => onExpense(e)}
                  aria-label={`Open ${formatCurrency(e.amount)} for ${e.name}, ${dayName(e.paid_on)}`}
                  className={`${TOUCH_TARGET} flex w-full items-center gap-3 py-2 text-left text-sm transition duration-150 ease-out hover:opacity-75`}
                >
                  <span className="w-14 shrink-0 tabular-nums text-stone-400">{dayName(e.paid_on)}</span>
                  <span className="min-w-0 flex-1">
                    <span className="block truncate font-medium text-stone-800">{e.name}</span>
                    {e.notes && <span className="block truncate text-xs text-stone-400">{e.notes}</span>}
                  </span>
                  <span className="shrink-0 font-medium tabular-nums text-stone-800">{formatCurrency(e.amount)}</span>
                  <ChevronIcon className="h-3.5 w-3.5 shrink-0 text-stone-300" />
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}
      <div className="mt-2 flex items-center justify-between border-t border-stone-200 pt-2 text-xs text-stone-500">
        <button type="button" onClick={onClose} className={`${TOUCH_TARGET} font-medium text-indigo-600`}>
          Close {monthName(row.month)}
        </button>
        {left !== null && (
          <span className="tabular-nums">
            Left: <span className="font-semibold text-stone-800">{signed(left)}</span>
          </span>
        )}
      </div>
    </div>
  );
}

/**
 * `month` is set in the Rent view, where a line is rent for that month: one
 * that arrived in a later month was paid late, one from an earlier month was
 * paid ahead. In All money a line is a whole payment, tagged with any other
 * month it was for.
 */
function MoneyLine({ entry: e, month }: { entry: MoneyEntry; month?: string }) {
  const kind = KIND[e.kind];
  const arrived = e.date.slice(0, 7);
  const tags: { label: string; late: boolean }[] = !month ? paymentMonths(e.amount_paise, e.other_months)
    : e.kind === "waived" || arrived === month ? []
    : [arrived > month ? { label: "Paid late", late: true } : { label: "Paid ahead", late: false }];
  const place = [e.room_name, e.bed_name].filter(Boolean).join(" · ");
  // One row from sm up. On a phone, two: date, name and amount on top, and
  // the details under the name — `sm:contents` dissolves that second row's
  // wrapper back into the single line.
  return (
    <li className="grid grid-cols-[3.5rem_minmax(0,1fr)_auto] items-center gap-x-3 gap-y-0.5 py-2 text-sm sm:flex">
      <span className="tabular-nums text-stone-400 sm:w-14 sm:shrink-0">{dayName(e.date)}</span>
      <span className="min-w-0 truncate sm:flex-1">
        <Link
          href={`/tenants/${e.tenant_id}`}
          onClick={(ev) => ev.stopPropagation()}
          className={`${TOUCH_LINK} font-medium text-stone-800 hover:text-indigo-600`}
        >
          {e.tenant_name}
        </Link>
        {place && <span className="ml-2 hidden text-xs text-stone-400 sm:inline">{place}</span>}
      </span>
      <span className={`text-right tabular-nums sm:order-last sm:w-24 ${kind.uncounted ? "text-stone-400" : kind.out ? "font-medium text-overdue-700" : "font-medium text-stone-800"}`}>
        {kind.out ? signed(-e.amount_paise) : formatCurrency(e.amount_paise)}
      </span>
      <span className="col-span-2 col-start-2 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-stone-400 sm:contents">
        <Badge tone={kind.tone}>{kind.label}</Badge>
        {tags.map((t) => <Badge key={t.label} tone={t.late ? "warning" : "info"}>{t.label}</Badge>)}
        <span className="sm:w-14">{payMethodLabel(e.payment_type)}</span>
        {e.of_paise ? <span className="whitespace-nowrap">part of {formatCurrency(e.of_paise)}</span> : null}
        {place && <span className="sm:hidden">{place}</span>}
      </span>
    </li>
  );
}

function RoomRow({ room }: { room: RoomInsight }) {
  // Colour by how well the room is filling: this table is scanned down the
  // occupancy column looking for the rooms that are not earning.
  const tone = room.percentage >= 75 ? "emerald" : room.percentage >= 40 ? "indigo" : "amber";

  return (
    <tr className="border-b border-stone-50 last:border-0">
      <td className="px-4 py-3">
        <Link
          href={`/sites/${room.site_id}/grid`}
          className="font-medium text-stone-800 transition duration-150 ease-out hover:text-indigo-600"
        >
          {room.room_name}
        </Link>
        <p className="truncate text-[11px] text-stone-400">{room.site_name}</p>
      </td>
      <td className="whitespace-nowrap px-4 py-3 tabular-nums text-stone-700">
        {room.total_beds > 0 ? `${room.occupied_now} of ${room.total_beds}` : "no beds"}
      </td>
      <td className="px-4 py-3">
        <div className="flex items-center gap-2">
          <span className="w-10 shrink-0 tabular-nums text-stone-700">
            {room.percentage.toFixed(0)}%
          </span>
          <span className="w-24 max-w-full">
            <Meter percent={room.percentage} tone={tone} />
          </span>
        </div>
      </td>
      <td className="px-4 py-3 text-right tabular-nums font-medium text-stone-800">
        {formatCurrency(room.collected_paise)}
      </td>
    </tr>
  );
}
