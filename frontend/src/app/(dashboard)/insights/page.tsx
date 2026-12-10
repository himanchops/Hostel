"use client";

import { Fragment, useCallback, useEffect, useRef, useState } from "react";
import Link from "next/link";
import { useAuth } from "@/contexts/auth";
import {
  dashboardApi, insightsApi, formatCurrency,
  type InsightsData, type MoneyEntry, type MoneyEntryKind, type MonthDetail,
  type RevenuePoint, type RoomInsight,
} from "@/lib/api";
import { payMethodLabel } from "@/lib/payMethod";
import { reportError } from "@/lib/reportError";
import {
  Badge, Banner, Button, Card, ChevronIcon, Collapsible, EmptyState,
  InfoTip, Meter, PageHeader, PageLoader, SegmentedControl, TOUCH_LINK, TOUCH_TARGET,
  type BadgeTone,
} from "@/components/ui";

/** 1m is "this month so far": the tiles then answer the bank-statement question directly. */
const RANGES = [1, 3, 6, 12] as const;
const RANGE_KEY = "insights:months";

/**
 * Two questions about the same money (backend money.go). Rent measures each
 * month's rent against how much of it has been paid, whenever the money came
 * (rentmonths.go); All money is every rupee in, minus what went back, by the
 * day it arrived, which is what the bank and the cash drawer show together.
 * The owner switches between them, so the page remembers the last one on
 * this device.
 */
type View = "rent" | "money";
const VIEW_KEY = "insights:view";

/**
 * Which lines of a month each view lists, so the lines add up to its row. The
 * Rent view's come from `rent_entries` (what paid the month's rent), All
 * money's from `entries` (what arrived in the month).
 */
const VIEW_KINDS: Record<View, MoneyEntryKind[]> = {
  rent: ["rent", "deposit_to_rent", "waived"],
  money: ["rent", "deposit", "returned"],
};

const KIND: Record<MoneyEntryKind, { label: string; tone: BadgeTone; out: boolean; noMoney?: boolean }> = {
  rent: { label: "Rent", tone: "success", out: false },
  deposit: { label: "Deposit", tone: "info", out: false },
  returned: { label: "Returned", tone: "warning", out: true },
  deposit_to_rent: { label: "Paid from deposit", tone: "neutral", out: false },
  advance_returned: { label: "Rent refunded", tone: "warning", out: true },
  // Listed in the Rent view, never added up: no money moved. It is
  // already out of the month's Expected figure (migration 017).
  waived: { label: "Waived", tone: "neutral", out: false, noMoney: true },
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

/** Nothing billed and no money moved. */
function isEmpty(r: RevenuePoint): boolean {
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
  // Every load takes a number. An answer that comes back after a newer load
  // started is dropped, which also covers tapping 12m then 1m in quick succession.
  const latest = useRef(0);

  // Read after mount, never during render: the server has no localStorage, and
  // a first render that disagreed with it would not hydrate. A private window
  // or blocked storage simply keeps the default.
  useEffect(() => {
    try {
      const saved = localStorage.getItem(VIEW_KEY);
      if (saved === "rent" || saved === "money") setViewState(saved);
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

  // Months before the first tenant ever arrived are dropped: twelve rows with
  // a hostel that opened in August would be nine rows of "—". A quiet month
  // after that stays, because a month with no money is itself the news.
  const allMonths = data?.revenue ?? [];
  const firstActive = allMonths.findIndex((r) => !isEmpty(r));
  const revenue = firstActive === -1 ? [] : allMonths.slice(firstActive);
  const sum = (f: (r: RevenuePoint) => number) => revenue.reduce((s, r) => s + f(r), 0);
  const totalCollected = sum((r) => r.collected_paise);
  const depositsNet = sum((r) => r.deposits_in_paise - r.deposit_returned_paise);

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
          <div className="mb-4">
            <SegmentedControl
              ariaLabel="What to count"
              value={view}
              onChange={setView}
              options={[
                { value: "rent" as View, label: "Rent" },
                { value: "money" as View, label: "All money" },
              ]}
            />
          </div>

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
            ) : (
              <>
                <Tile
                  label="Money in, net"
                  value={signed(sum((r) => r.net_in_paise))}
                  note="rent and deposits, minus what went back"
                />
                {/* Net, not "in": a month where people only left would read ₹0
                    while ₹30,900 of deposits went back out. */}
                <Tile
                  label="Deposits, net"
                  value={depositsNet > 0 ? `+${formatCurrency(depositsNet)}` : signed(depositsNet)}
                  valueClassName={depositsNet < 0 ? "text-overdue-700" : undefined}
                  note={`${formatCurrency(sum((r) => r.deposits_in_paise))} in · ${formatCurrency(sum((r) => r.deposit_returned_paise))} back`}
                />
                <Tile
                  label="Deposits you hold"
                  value={formatCurrency(data.deposits_held_paise)}
                  note="right now, owed back when people leave"
                />
              </>
            )}
          </div>

          <Card padding="none" className="mb-4 min-w-0">
            {revenue.length === 0 ? (
              <EmptyState
                title="Nothing billed yet"
                message="Once a tenant is placed in a bed, each month's rent and money shows up here."
              />
            ) : (
              token && <MonthTable rows={[...revenue].reverse()} view={view} token={token} ahead={ahead} />
            )}
          </Card>
          {view === "rent" && revenue.length > 0 && (
            <p className="-mt-2 mb-4 px-1 text-xs text-stone-400">
              A month&rsquo;s rent counts as paid once it is paid, whenever the money came. For money by the day it arrived, see All money.
            </p>
          )}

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
        </>
      )}
    </div>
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
function MonthTable({ rows, view, token, ahead }: {
  rows: RevenuePoint[]; view: View; token: string; ahead: { paise: number; until: string } | null;
}) {
  const [open, setOpen] = useState<string | null>(null);
  const [details, setDetails] = useState<Record<string, MonthDetail | "loading" | { error: string }>>({});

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

  const cols = view === "rent" ? 3 : 5;
  const th = "px-3 py-2 text-right font-medium first:pl-4 first:text-left last:pr-4";
  const td = "px-3 py-3 text-right tabular-nums first:pl-4 first:text-left last:pr-4";
  // On a phone the three parts of the money view fold into a line under the
  // net figure. Scrolling sideways would hide the one column that matters.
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
            ) : (
              <>
                <th className={`${th} ${part}`}>Rent</th>
                <th className={`${th} ${part}`}>Deposits in</th>
                <th className={`${th} ${part}`}>Returned</th>
                <th className={th}>Net in</th>
              </>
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
                          <span className="block text-[11px] text-stone-400">{signed(-r.waived_paise)} waived</span>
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
                  ) : (
                    <>
                      <td className={`${td} ${part} text-stone-600`}>{r.rent_paid_paise ? formatCurrency(r.rent_paid_paise) : "—"}</td>
                      <td className={`${td} ${part} text-stone-600`}>{r.deposits_in_paise ? `+${formatCurrency(r.deposits_in_paise)}` : "—"}</td>
                      <td className={`${td} ${part} text-stone-600`}>{r.returned_paise ? signed(-r.returned_paise) : "—"}</td>
                      <td className={td}>
                        <span className={`font-medium ${r.net_in_paise < 0 ? "text-overdue-700" : "text-stone-800"}`}>{signed(r.net_in_paise)}</span>
                        <span className="block text-[11px] font-normal text-stone-400 sm:hidden">
                          {[
                            r.rent_paid_paise ? `${formatCurrency(r.rent_paid_paise)} rent` : "",
                            r.deposits_in_paise ? `+${formatCurrency(r.deposits_in_paise)} dep.` : "",
                            r.returned_paise ? `${signed(-r.returned_paise)} back` : "",
                          ].filter(Boolean).join(" · ")}
                        </span>
                      </td>
                    </>
                  )}
                </tr>
                {isOpen && (
                  <tr className="border-b border-stone-100 bg-stone-50/60">
                    <td colSpan={cols} className="px-4 py-3">
                      <MonthLines detail={details[r.month]} view={view} row={r} onClose={() => {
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

/** Lines shown before "Show all": a month of 45 rent payments is a page of its own. */
const LINES_SHOWN = 10;

function MonthLines({
  detail, view, row, onClose,
}: {
  detail: MonthDetail | "loading" | { error: string } | undefined;
  view: View;
  row: RevenuePoint;
  onClose: () => void;
}) {
  const [all, setAll] = useState(false);
  if (!detail || detail === "loading") return <p className="text-sm text-stone-400">Loading {monthName(row.month)}…</p>;
  if ("error" in detail) return <p className="text-sm text-red-600">{detail.error}</p>;

  const kinds = VIEW_KINDS[view];
  const lines = (view === "rent" ? detail.rent_entries : detail.entries).filter((e) => kinds.includes(e.kind));
  if (lines.length === 0) {
    return (
      <p className="text-sm text-stone-400">
        {view === "rent" ? `None of ${monthName(row.month)}'s rent paid yet.` : `Nothing came in or went out in ${monthName(row.month)}.`}
      </p>
    );
  }
  // A waiver is listed but adds nothing: no money moved.
  const value = (e: MoneyEntry) => (KIND[e.kind].noMoney ? 0 : KIND[e.kind].out ? -e.amount_paise : e.amount_paise);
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
          const sum = KIND[k].noMoney
            ? of.reduce((s, e) => s + e.amount_paise, 0)
            : of.reduce((s, e) => s + value(e), 0);
          return (
            <span key={k} className="tabular-nums">
              {KIND[k].label} <span className="text-stone-400">×{of.length}</span>{" "}
              <span className={KIND[k].noMoney ? "text-stone-400" : "font-medium text-stone-700"}>{signed(sum)}</span>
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
          {view === "rent" ? "Paid" : "Net in"}: <span className="font-semibold text-stone-800">{signed(total)}</span>
        </span>
      </div>
    </div>
  );
}

/**
 * `month` is set in the Rent view, where a line is rent for that month: one
 * that arrived in a later month was paid late, one from an earlier month was
 * paid ahead.
 */
function MoneyLine({ entry: e, month }: { entry: MoneyEntry; month?: string }) {
  const kind = KIND[e.kind];
  const arrived = e.date.slice(0, 7);
  const timing = !month || e.kind === "waived" ? null
    : arrived > month ? { label: "Paid late", tone: "warning" as BadgeTone }
    : arrived < month ? { label: "Paid ahead", tone: "info" as BadgeTone }
    : null;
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
      <span className={`text-right tabular-nums sm:order-last sm:w-24 ${kind.noMoney ? "text-stone-400" : kind.out ? "font-medium text-overdue-700" : "font-medium text-stone-800"}`}>
        {kind.out ? signed(-e.amount_paise) : formatCurrency(e.amount_paise)}
      </span>
      <span className="col-span-2 col-start-2 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-stone-400 sm:contents">
        <Badge tone={kind.tone}>{kind.label}</Badge>
        {timing && <Badge tone={timing.tone}>{timing.label}</Badge>}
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
