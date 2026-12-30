"use client";

import { useEffect, useState } from "react";
import Link from "next/link";
import { useAuth } from "@/contexts/auth";
import {
  dashboardApi,
  paymentsBoardApi,
  DashboardData,
  formatCurrency,
  type OtherMonths,
} from "@/lib/api";
import { departureFacts, dueSoon, localToday } from "@/lib/due";
import { payMethodLabel } from "@/lib/payMethod";
import { reportError } from "@/lib/reportError";
import { ExpenseSheet } from "@/components/ExpenseSheet";
import {
  AlertIcon,
  Badge,
  BedIcon,
  Button,
  Card,
  CountBadge,
  EmptyState,
  PageHeader,
  PageLoader,
  RupeeIcon,
  UsersIcon,
  buttonClasses,
  TOUCH_TARGET,
} from "@/components/ui";

/**
 * Signed up within the last day. "Welcome back" greeted an owner who had
 * never been here before; the sign-up date says so without waiting for the
 * dashboard to load, so the heading never changes under them.
 */
function isNewOwner(createdAt?: string): boolean {
  return !!createdAt && Date.now() - new Date(createdAt).getTime() < 86_400_000;
}

export default function DashboardPage() {
  const { owner, token } = useAuth();
  const [data, setData] = useState<DashboardData | null>(null);
  const [loading, setLoading] = useState(true);
  const [dueThisWeek, setDueThisWeek] = useState(0);
  const [addingExpense, setAddingExpense] = useState(false);

  useEffect(() => {
    if (!token) return;
    // Who to expect money from, as Payments lists them. A count, not a second
    // list: the list lives on Payments, where each row can be recorded.
    paymentsBoardApi
      .get(token)
      .then((b) => setDueThisWeek(b.stays.filter((r) => dueSoon(r, localToday())).length))
      .catch(() => {});
    dashboardApi
      .get(token)
      .then(setData)
      .catch(() => {})
      .finally(() => setLoading(false));
  }, [token]);

  const occ = data?.occupancy;
  const rev = data?.revenue;
  const alerts = data?.alerts;

  return (
    <div className="p-4 sm:p-6 lg:p-8">
      <PageHeader
        title={`${isNewOwner(owner?.created_at) ? "Welcome" : "Welcome back"}, ${owner?.name?.split(" ")[0] ?? ""}`}
        subtitle="Here's an overview of your properties"
        actions={<Button variant="secondary" size="sm" onClick={() => setAddingExpense(true)}>Add expense</Button>}
      />

      {/* One place for everything waiting on the owner, rather than a stack of
          competing banners. */}
      {!loading && alerts &&
        (alerts.pending_tenants > 0 || alerts.pending_payments > 0 || alerts.departures_due > 0 || alerts.bills_due > 0 || dueThisWeek > 0) && (
        <Card title="Needs attention" className="mb-6">
          <div className="divide-y divide-stone-100">
            {alerts.pending_tenants > 0 && (
              <AttentionRow
                href="/pending"
                count={alerts.pending_tenants}
                tone="warning"
                label={`pending registration${alerts.pending_tenants !== 1 ? "s" : ""} awaiting approval`}
              />
            )}
            {dueThisWeek > 0 && (
              <AttentionRow
                href="/payments"
                count={dueThisWeek}
                tone="warning"
                label={`${dueThisWeek === 1 ? "tenant" : "tenants"} due to pay this week`}
              />
            )}
            {alerts.pending_payments > 0 && (
              <AttentionRow
                href="/pending?tab=payments"
                count={alerts.pending_payments}
                tone="info"
                label={`payment proof${alerts.pending_payments !== 1 ? "s" : ""} awaiting approval`}
              />
            )}
            {/* Nothing ends a stay on a date, because people overstay and
                leave early. This is the queue of "did they actually go?" —
                questions only the owner can answer. */}
            {alerts.departures_due > 0 && (
              <AttentionRow
                href="#vacating"
                count={alerts.departures_due}
                tone="danger"
                label={`departure${alerts.departures_due !== 1 ? "s" : ""} past their date — confirm or reschedule`}
              />
            )}
            {alerts.bills_due > 0 && (
              <AttentionRow
                href="/insights?view=expenses"
                count={alerts.bills_due}
                tone="info"
                label={`monthly bill${alerts.bills_due !== 1 ? "s" : ""} not entered yet`}
              />
            )}
          </div>
        </Card>
      )}

      {/* Stat cards */}
      {loading ? (
        <PageLoader />
      ) : (
        <div className="mb-8 grid grid-cols-2 gap-4 lg:grid-cols-4">
          <StatCard
            label="Total Beds"
            value={(occ?.total_beds ?? 0).toString()}
            icon={<BedIcon className="h-4 w-4" />}
            tone="neutral"
          />
          <StatCard
            label="Occupied"
            value={(occ?.occupied_beds ?? 0).toString()}
            icon={<UsersIcon className="h-4 w-4" />}
            tone="indigo"
            // Today's beds. Insights averages the month's nights, so it reads lower
            // while rooms fill up; each label says which question it answers.
            note={occ && occ.total_beds > 0 ? `${occ.percentage.toFixed(0)}% full today` : undefined}
          />
          <StatCard
            // How much of this month's own rent is paid, whenever it came
            // (backend rentmonths.go). Rent that came in for other months is
            // said underneath, so the money that came in is all on the tile.
            label={`${LONG_MONTHS[Number(localToday().slice(5, 7)) - 1]} rent paid`}
            value={formatCurrency(rev?.collected_this_month ?? 0)}
            icon={<RupeeIcon className="h-4 w-4" />}
            tone="emerald"
            /* This figure is the last row of the Insights table: both read the
               same rent ledger. Linking makes that a doorway rather than a
               duplicate. */
            href="/insights"
            // Rent only (owner, 27 Oct 2026). Deposits and refunds are
            // Insights → All money.
            note={rev && rev.expected_this_month > 0 ? `of ${formatCurrency(rev.expected_this_month)} expected` : undefined}
            extra={rev ? otherMonthLines(rev.other_months) : undefined}
            progress={
              rev && rev.expected_this_month > 0
                ? Math.min(100, (rev.collected_this_month / rev.expected_this_month) * 100)
                : undefined
            }
          />
          <StatCard
            label="Overdue"
            value={formatCurrency(rev?.overdue_amount ?? 0)}
            icon={<AlertIcon className="h-4 w-4" />}
            tone={(rev?.overdue_amount ?? 0) > 0 ? "red" : "neutral"}
            valueClassName={(rev?.overdue_amount ?? 0) > 0 ? "text-overdue-700" : undefined}
            stripe={(rev?.overdue_amount ?? 0) > 0}
            note={
              (rev?.overdue_amount ?? 0) > 0
                ? (rev?.moved_out_owed ?? 0) > 0
                  // Named, because it is money from people who no longer
                  // live here and an owner reading "overdue" expects rooms.
                  ? `incl. ${formatCurrency(rev!.moved_out_owed)} from tenants who moved out · chase it from Payments →`
                  : "chase it from Payments →"
                : undefined
            }
            href={(rev?.overdue_amount ?? 0) > 0 ? "/payments" : undefined}
          />
        </div>
      )}

      {/* No setup yet */}
      {!loading && occ && occ.total_beds === 0 && (
        <EmptyState
          icon={<BedIcon className="h-8 w-8" />}
          title="No beds set up yet"
          message="Add a site with rooms and beds, and the grid and money figures fill in from there."
          action={
            <Link href="/sites" className={buttonClasses({ size: "sm" })}>
              Set up your first site
            </Link>
          }
        />
      )}

      {/* Main two-column section.

          lg:items-start so a short card stops stretching to match a tall one.
          A card that ends where its content ends reads as "that's all there
          is"; a stretched one reads as "something failed to load". Scoped to
          lg: because below 1024px this is a single column anyway. */}
      {(!loading && occ && occ.total_beds > 0) && (
        <div className="mb-8 grid grid-cols-1 gap-6 lg:grid-cols-2 lg:items-start">
          <div id="vacating" className="scroll-mt-6">
          <Card title="Vacating Soon">
            {data!.vacating_soon.length === 0 ? (
              <EmptyState compact message="No one has given notice." />
            ) : (
              <PeekList
                count={data!.vacating_soon.length}
                truncated={data!.vacating_truncated}
                noun="notices"
              >
                {(limit) =>
                  data!.vacating_soon.slice(0, limit).map((v) => (
                    <Link
                      key={v.stay_id}
                      href={`/tenants/${v.tenant_id}`}
                      className={ROW}
                    >
                      <div className="min-w-0 flex-1">
                        <p className="truncate text-sm font-medium text-stone-900">{v.tenant_name}</p>
                        <p className="truncate text-xs text-stone-500">
                          {v.site_name} · {v.room_name} · {v.bed_name}
                        </p>
                        <p className="mt-0.5 text-xs text-stone-700">
                          {departureFacts(v, localToday()).map((fact, i) => (
                            <span key={i}>
                              {i > 0 && " · "}
                              <span className="whitespace-nowrap">{fact}</span>
                            </span>
                          ))}
                        </p>
                      </div>
                      {v.days_overdue > 0 && (
                        // The grid's name for the same state, so the two
                        // screens ask the same question in the same words.
                        <div className="shrink-0">
                          <Badge tone="danger">Confirm departure</Badge>
                        </div>
                      )}
                    </Link>
                  ))
                }
              </PeekList>
            )}
          </Card>
          </div>

          <Card title="Recent Payments">
            {data!.recent_payments.length === 0 ? (
              <EmptyState compact message="No payments recorded yet." />
            ) : (
              <PeekList
                count={data!.recent_payments.length}
                truncated={data!.recent_payments_truncated}
                noun="payments"
              >
                {(limit) =>
                  data!.recent_payments.slice(0, limit).map((p) => (
                    <Link
                      key={p.id}
                      /* p.tenant_id, never p.id — that one is the payment. */
                      href={`/tenants/${p.tenant_id}`}
                      className={ROW}
                    >
                      <div className="min-w-0 flex-1">
                        <p className="truncate text-sm font-medium text-stone-900">{p.tenant_name}</p>
                        <p className="truncate text-xs text-stone-500">
                          {p.site_name} · {p.room_name} · {p.bed_name}
                        </p>
                      </div>
                      <div className="shrink-0 space-y-1 text-right">
                        <p className="text-sm font-semibold tabular-nums text-stone-900">
                          {formatCurrency(p.amount)}
                        </p>
                        <p className="text-xs tabular-nums text-stone-400">{p.payment_date}</p>
                        <Badge tone={p.payment_type === "cash" ? "neutral" : "success"}>
                          {payMethodLabel(p.payment_type)}
                        </Badge>
                        {/* Listed, because the money arrived — but labelled,
                            because "Collected this month" leaves it out. */}
                        {p.kind === "deposit" && <Badge tone="info" className="ml-1">Deposit</Badge>}
                      </div>
                    </Link>
                  ))
                }
              </PeekList>
            )}
          </Card>
        </div>
      )}

      {/* Per-site occupancy */}
      {!loading && occ && occ.sites.length > 0 && (
        <Card
          title="Sites"
          action={
            <Link href="/sites" className={buttonClasses({ size: "sm" })}>
              Manage sites
            </Link>
          }
        >
          <div className="divide-y divide-stone-100">
            {occ.sites.map((site) => (
              <Link
                key={site.site_id}
                href={`/sites/${site.site_id}/grid`}
                className={`${TOUCH_TARGET} flex items-center gap-4 py-3 transition duration-150 ease-out first:pt-0 last:pb-0 hover:opacity-75`}
              >
                <div className="min-w-0 flex-1">
                  <p className="truncate text-sm font-medium text-stone-900">{site.site_name}</p>
                  <p className="text-xs tabular-nums text-stone-500">
                    {site.occupied_beds} / {site.total_beds} beds occupied
                    {site.arriving_beds > 0 && ` · ${site.arriving_beds} arriving`}
                  </p>
                </div>
                <div className="flex items-center gap-3">
                  {/* Utilisation, not bed status: a nearly-full site goes
                      emerald. This is the one deliberate exception to "green
                      means paid" — noted in DESIGN_PLAN Phase D2. */}
                  <div className="h-2 w-24 overflow-hidden rounded-full bg-stone-100">
                    <div
                      className={`h-full rounded-full ${site.percentage >= 90 ? "bg-emerald-500" : "bg-indigo-500"}`}
                      style={{ width: `${site.percentage}%` }}
                    />
                  </div>
                  <span className="w-10 text-right text-xs font-medium tabular-nums text-stone-600">
                    {site.percentage.toFixed(0)}%
                  </span>
                </div>
              </Link>
            ))}
          </div>
        </Card>
      )}

      {addingExpense && token && (
        <ExpenseSheet
          token={token}
          onClose={() => setAddingExpense(false)}
          // The one figure here an expense changes is the count of bills waiting.
          onSaved={() => dashboardApi.get(token).then(setData).catch((e) => reportError(e, { where: "dashboard after an expense" }))}
        />
      )}
    </div>
  );
}

const STAT_TONES = {
  neutral: "bg-stone-100 text-stone-500",
  indigo: "bg-indigo-50 text-indigo-600",
  emerald: "bg-emerald-50 text-emerald-600",
  red: "bg-overdue-100 text-overdue-700",
};

/**
 * One number, with an icon to find it by and an optional note underneath.
 *
 * The overdue card gets a left stripe when it is non-zero — the one figure on
 * this page that should be able to catch the owner's eye from across the room,
 * and the only one that becomes a link, because seeing it always leads to the
 * same next step.
 */
/**
 * The row recipe shared by both dashboard lists and the Sites list: a link that
 * fills the row, so the whole strip is the hit target rather than just the name.
 */
const ROW =
  "flex items-start justify-between gap-3 py-3 transition duration-150 ease-out first:pt-0 last:pb-0 hover:opacity-75";

const PEEK = 5;

/**
 * Shows the first few rows and offers the rest, rather than rendering all ten.
 *
 * Chosen over a max-height scroll box for two reasons: there is not one vertical
 * nested scroller in this app, and a
 * scroll box hides the truncation exactly as silently as rendering ten did —
 * reaching the bottom of it tells you nothing about whether the server sent ten
 * or ten-of-forty. The button says the number out loud instead.
 */
function PeekList({
  count,
  truncated,
  noun,
  children,
}: {
  count: number;
  /** The server capped the list, so `count` is a floor and not a total. */
  truncated: boolean;
  noun: string;
  children: (limit: number) => React.ReactNode;
}) {
  const [expanded, setExpanded] = useState(false);
  const limit = expanded ? count : PEEK;

  return (
    <>
      <div className="divide-y divide-stone-100">{children(limit)}</div>

      {count > PEEK && (
        <button
          type="button"
          onClick={() => setExpanded((v) => !v)}
          aria-expanded={expanded}
          className="mt-1 w-full border-t border-stone-100 pt-3 text-left text-[13px] font-medium text-indigo-600 transition duration-150 ease-out hover:text-indigo-700"
        >
          {expanded ? "Show fewer" : `Show all ${count}`}
        </button>
      )}

      {truncated && expanded && (
        <p className="mt-2 text-xs text-stone-400">
          Only the {count} most recent {noun} are shown.
        </p>
      )}
    </>
  );
}

const SHORT_MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
const LONG_MONTHS = [
  "January", "February", "March", "April", "May", "June",
  "July", "August", "September", "October", "November", "December",
];

/** "Nov" or "Oct–Nov", from "2026-10" and "2026-11". */
function monthRange(from?: string, to?: string): string {
  const short = (m: string) => SHORT_MONTHS[Number(m.slice(5, 7)) - 1];
  if (!from) return "";
  return !to || to === from ? short(from) : `${short(from)}–${short(to)}`;
}

/** A line each for late rent and rent paid ahead that came in this month; none when there was none. */
function otherMonthLines(o: OtherMonths): string[] {
  return [
    o.late_paise > 0 ? `+${formatCurrency(o.late_paise)} late rent for ${monthRange(o.late_from, o.late_to)}` : "",
    o.ahead_paise > 0 ? `+${formatCurrency(o.ahead_paise)} paid ahead for ${monthRange(o.ahead_from, o.ahead_to)}` : "",
  ].filter(Boolean);
}

function StatCard({
  label,
  value,
  icon,
  tone = "neutral",
  note,
  extra,
  valueClassName,
  progress,
  stripe = false,
  href,
}: {
  label: string;
  value: string;
  icon: React.ReactNode;
  tone?: keyof typeof STAT_TONES;
  note?: string;
  /** Short lines under the note, in green: money that came in beside the figure. */
  extra?: string[];
  valueClassName?: string;
  /** 0–100; renders a thin bar under the value. */
  progress?: number;
  stripe?: boolean;
  href?: string;
}) {
  const body = (
    <>
      <div className="flex items-start justify-between gap-2">
        <p className="text-[13px] text-stone-500">{label}</p>
        <span className={`flex h-7 w-7 shrink-0 items-center justify-center rounded-lg ${STAT_TONES[tone]}`}>
          {icon}
        </span>
      </div>
      <p className={`mt-1 text-2xl font-bold tabular-nums text-stone-900 ${valueClassName ?? ""}`}>
        {value}
      </p>
      {progress !== undefined && (
        <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-stone-100">
          <div
            className="h-full rounded-full bg-emerald-500 transition-all duration-150 ease-out"
            style={{ width: `${progress}%` }}
          />
        </div>
      )}
      {note && <p className="mt-1 whitespace-pre-line text-xs tabular-nums text-stone-400">{note}</p>}
      {extra?.map((line) => (
        <p key={line} className="mt-0.5 text-xs tabular-nums text-emerald-700">{line}</p>
      ))}
    </>
  );

  const className = stripe ? "border-l-[3px] border-l-overdue-500" : "";

  if (href) {
    return (
      <Link href={href} className="block transition duration-150 ease-out hover:opacity-80">
        <Card className={className}>{body}</Card>
      </Link>
    );
  }
  return <Card className={className}>{body}</Card>;
}

/** A row in "Needs attention": count, what it is, and where to deal with it. */
function AttentionRow({
  href,
  count,
  tone,
  label,
}: {
  href: string;
  count: number;
  tone: "warning" | "info" | "danger";
  label: string;
}) {
  return (
    <Link
      href={href}
      className={`${TOUCH_TARGET} flex items-center gap-3 py-3 text-sm transition duration-150 ease-out first:pt-0 last:pb-0 hover:opacity-75`}
    >
      <CountBadge tone={tone}>{count}</CountBadge>
      <span className="text-stone-700">{label}</span>
      <span className="ml-auto text-stone-400">→</span>
    </Link>
  );
}
