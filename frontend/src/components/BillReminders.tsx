"use client";

import { useState } from "react";
import { ApiError, DueBill, expensesApi, formatCurrency } from "@/lib/api";
import { billDue } from "@/lib/expenses";
import { daysUntil, localToday } from "@/lib/due";
import { Button, Card, FormError, Modal, useToast } from "@/components/ui";

const LONG_MONTHS = [
  "January", "February", "March", "April", "May", "June",
  "July", "August", "September", "October", "November", "December",
];

/** Monthly bills not entered yet, each a tap from the form. Nothing when none wait. */
export function BillReminders({ bills, token, onEnter, onChanged }: {
  bills: DueBill[];
  token: string;
  onEnter: (bill: DueBill) => void;
  /** One was skipped or stopped. */
  onChanged: () => void;
}) {
  const [asking, setAsking] = useState<DueBill | null>(null);
  if (bills.length === 0) return null;
  const today = localToday();
  return (
    <Card title="Monthly bills to enter" className="mb-4">
      <ul className="divide-y divide-stone-100">
        {bills.map((b) => (
          <li key={b.id} className="flex flex-wrap items-center gap-x-3 gap-y-2 py-2.5 first:pt-0 last:pb-0">
            <div className="min-w-0 flex-1 basis-48">
              <p className="truncate text-sm font-medium text-stone-900">{b.name}</p>
              <p className="text-xs tabular-nums text-stone-500">
                <span className={daysUntil(b.due_date, today) < 0 ? "font-medium text-overdue-700" : undefined}>
                  {billDue(b, today)}
                </span>
                {b.last_paise > 0 && ` · ${formatCurrency(b.last_paise)} last time`}
              </p>
            </div>
            <Button variant="ghost" size="sm" onClick={() => setAsking(b)} aria-label={`No ${b.name} bill this month`}>
              Not this month…
            </Button>
            <Button variant="secondary" size="sm" onClick={() => onEnter(b)} aria-label={`Enter ${b.name}`}>
              Enter
            </Button>
          </li>
        ))}
      </ul>
      {asking && <NoBill bill={asking} token={token} onClose={() => setAsking(null)} onDone={onChanged} />}
    </Card>
  );
}

/** Skip one month, or stop for good. Two different answers, so it asks. */
function NoBill({ bill, token, onClose, onDone }: {
  bill: DueBill; token: string; onClose: () => void; onDone: () => void;
}) {
  const toast = useToast();
  const [error, setError] = useState("");
  const [saving, setSaving] = useState<"skip" | "stop" | null>(null);
  const month = LONG_MONTHS[Number(bill.month.slice(5, 7)) - 1];

  async function run(which: "skip" | "stop") {
    setError("");
    setSaving(which);
    try {
      if (which === "skip") await expensesApi.skipBill(token, bill.id, bill.month);
      else await expensesApi.stopBill(token, bill.id);
      toast.success(which === "skip" ? `No ${bill.name} bill for ${month}` : `No more reminders for ${bill.name}`);
      onClose();
      onDone();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "That didn't save. Try again.");
      setSaving(null);
    }
  }

  return (
    <Modal open onClose={onClose} title={`No ${bill.name} bill for ${month}?`}>
      <p className="text-sm text-stone-600">
        Skip {month} and you&rsquo;re reminded again next month. Or stop the reminders; what you&rsquo;ve entered stays.
      </p>
      {error && <div className="mt-3"><FormError>{error}</FormError></div>}
      <div className="mt-4 flex flex-wrap justify-end gap-2">
        <Button variant="secondary" onClick={() => run("stop")} loading={saving === "stop"} disabled={saving !== null}>
          Stop reminding me
        </Button>
        <Button onClick={() => run("skip")} loading={saving === "skip"} disabled={saving !== null}>
          Skip {month}
        </Button>
      </div>
    </Modal>
  );
}
