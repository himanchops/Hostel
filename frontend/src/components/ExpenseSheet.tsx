"use client";

import { useEffect, useState } from "react";
import {
  ApiError, DueBill, Expense, ExpenseForm, ExpenseInput, expensesApi, formatCurrency, formatDay,
} from "@/lib/api";
import { billDue } from "@/lib/expenses";
import { localToday, localYesterday } from "@/lib/due";
import { parseRupees } from "@/lib/settlement";
import {
  Button, ChipGroup, Field, FormError, Input, Modal, SegmentedControl, TOUCH_TARGET, useConfirm, useToast,
} from "@/components/ui";

type DayChoice = "today" | "yesterday" | "other";
const DAY_CHOICES: readonly { value: DayChoice; label: string }[] = [
  { value: "today", label: "Today" },
  { value: "yesterday", label: "Yesterday" },
  { value: "other", label: "Another day" },
];

/** Not a name anything is saved under: it opens the box that asks for one. */
const OTHER = "\u0000other";

/** The owner's own names shown as buttons; older ones still match when typed. */
const OWN_SHOWN = 7;

/**
 * Add an expense, enter a monthly bill, or correct an expense: one form, from
 * the dashboard and Insights alike (owner, Dec 2026).
 *
 * "Other" always asks what it was, and the answer becomes a button next time.
 * "Comes every month" only reminds; every amount is typed by the owner,
 * because a guessed electricity bill would look like a real one.
 *
 * Render it only while open, with a key, so each opening starts fresh.
 */
export function ExpenseSheet({
  token, expense, bill, onClose, onSaved,
}: {
  token: string;
  /** The expense to correct; leave out to add one. */
  expense?: Expense;
  /** The reminder being answered: its name and last amount are filled in. */
  bill?: DueBill;
  onClose: () => void;
  onSaved: () => void;
}) {
  const toast = useToast();
  const confirm = useConfirm();
  const [form, setForm] = useState<ExpenseForm | null>(null);
  const [formError, setFormError] = useState("");
  const [amount, setAmount] = useState(() => {
    const paise = expense?.amount ?? bill?.last_paise ?? 0;
    return paise > 0 ? String(paise / 100) : "";
  });
  const [choice, setChoice] = useState<string | null>(expense?.name ?? bill?.name ?? null);
  const [otherName, setOtherName] = useState("");
  const [day, setDay] = useState<DayChoice>(expense ? "other" : "today");
  const [otherDate, setOtherDate] = useState(expense?.paid_on ?? localYesterday());
  const [notes, setNotes] = useState(expense?.notes ?? "");
  // null until touched: until then they say what the reminder already is.
  const [monthlyPicked, setMonthly] = useState<boolean | null>(null);
  const [dueDayTyped, setDueDay] = useState<string | null>(null);
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);

  function loadForm() {
    setFormError("");
    expensesApi.form(token).then(setForm).catch((err) =>
      setFormError(err instanceof ApiError ? err.message : "Could not load the list."));
  }
  useEffect(() => {
    let gone = false;
    expensesApi.form(token)
      .then((f) => { if (!gone) setForm(f); })
      .catch((err) => { if (!gone) setFormError(err instanceof ApiError ? err.message : "Could not load the list."); });
    return () => { gone = true; };
  }, [token]);

  const paidOn = day === "today" ? localToday() : day === "yesterday" ? localYesterday() : otherDate;
  const name = choice === OTHER ? otherName.trim().replace(/\s+/g, " ") : choice ?? "";
  const running = form?.bills.find((b) => b.name.toLowerCase() === name.toLowerCase());
  const canRepeat = form !== null && choice !== null;
  const monthly = canRepeat && (monthlyPicked ?? !!running);
  const dueDay = dueDayTyped ?? String(running?.due_day ?? (Number(paidOn.slice(8, 10)) || 1));
  const paise = parseRupees(amount);

  // The app's names, then the owner's, always including the one picked.
  const shown = form ? [...form.names, ...form.own.slice(0, OWN_SHOWN)] : [];
  if (choice && choice !== OTHER && !shown.includes(choice)) shown.push(choice);
  const chips = [...shown.map((n) => ({ value: n, label: n })), { value: OTHER, label: "Other" }];

  function pick(next: string) {
    setChoice(next);
    setError("");
    // The tick belongs to the name; another name has its own answer.
    setMonthly(null);
    setDueDay(null);
  }

  /** A one-off needn't stay a button. What was entered under it keeps the name. */
  async function removeButton(own: string) {
    setError("");
    try {
      await expensesApi.hideName(token, own);
      setForm((f) => f && { ...f, own: f.own.filter((n) => n !== own) });
      // Correcting an expense of that name, it is still what this one was for.
      if (own !== (expense?.name ?? bill?.name)) setChoice(null);
      toast.success(`${own} button removed. Its expenses stay.`);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "The button wasn't removed. Try again.");
    }
  }

  async function save(e: React.FormEvent) {
    e.preventDefault();
    if (paise === null || paise <= 0) return setError("Type the amount in rupees, like 2500.");
    if (choice === null) return setError("Pick what it was for.");
    if (!name) return setError("Say what it was for, like Painting.");
    if (!paidOn) return setError("Pick the day it was paid.");
    const dueOn = Number(dueDay);
    if (monthly && !(Number.isInteger(dueOn) && dueOn >= 1 && dueOn <= 31)) {
      return setError("The due day is a number from 1 to 31.");
    }
    const data: ExpenseInput = { name, amount: paise, paid_on: paidOn, notes: notes.trim() || undefined };
    if (canRepeat) {
      data.monthly = monthly;
      if (monthly) data.due_day = dueOn;
    }
    setError("");
    setSaving(true);
    try {
      const saved = expense
        ? await expensesApi.update(token, expense.id, data)
        : await expensesApi.create(token, data);
      toast.success(expense ? "Expense changed" : `${formatCurrency(saved.amount)} for ${saved.name} saved`);
      onSaved();
      onClose();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "That didn't save. Try again.");
    } finally {
      setSaving(false);
    }
  }

  async function remove() {
    if (!expense) return;
    const ok = await confirm({
      title: `Delete ${formatCurrency(expense.amount)} for ${expense.name}?`,
      message: `Paid ${formatDay(expense.paid_on)}. Use this when it was entered by mistake.`,
      confirmLabel: "Delete",
      tone: "danger",
    });
    if (!ok) return;
    setError("");
    setSaving(true);
    try {
      await expensesApi.delete(token, expense.id);
      toast.success("Expense deleted");
      onSaved();
      onClose();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "That didn't delete. Try again.");
    } finally {
      setSaving(false);
    }
  }

  const title = expense ? "Change expense" : bill ? `${bill.name}, ${billDue(bill, localToday())}` : "Add expense";

  return (
    <Modal open onClose={onClose} title={title}>
      <form onSubmit={save} className="space-y-4">
        <Field label="Amount (₹)">
          <Input
            inputMode="decimal"
            value={amount}
            onChange={(e) => { setAmount(e.target.value); setError(""); }}
            onFocus={(e) => e.target.select()}
            autoFocus={!expense}
            className="w-40"
          />
        </Field>

        <Labelled label="What was it for?">
          {form ? (
            <ChipGroup options={chips} value={choice} onChange={pick} ariaLabel="What was it for?" />
          ) : formError ? (
            <p className="text-sm text-red-600">
              {formError}{" "}
              <button type="button" onClick={loadForm} className={`${TOUCH_TARGET} font-medium underline`}>Retry</button>
            </p>
          ) : (
            <p className="text-sm text-stone-400">Loading…</p>
          )}
          {choice !== null && form?.own.includes(choice) && (
            <button
              type="button"
              onClick={() => removeButton(choice)}
              disabled={saving}
              // Not TOUCH_LINK: it reaches up over the buttons, and a low tap on
              // one of them would remove it.
              className={`${TOUCH_TARGET} mt-1 block text-left text-xs text-stone-500 underline underline-offset-2 hover:text-stone-800`}
            >
              Remove the {choice} button
            </button>
          )}
        </Labelled>
        {choice === OTHER && (
          <Field label="What was it?" hint="It becomes a button here next time.">
            <Input
              value={otherName}
              onChange={(e) => { setOtherName(e.target.value); setError(""); }}
              maxLength={40}
              placeholder="Painting"
              autoFocus
            />
          </Field>
        )}

        <div className="flex flex-wrap items-end gap-3">
          {!expense && (
            <Labelled label="Paid on">
              <SegmentedControl options={DAY_CHOICES} value={day} onChange={setDay} ariaLabel="Paid on" />
            </Labelled>
          )}
          {day === "other" && (
            <Field label={expense ? "Paid on" : "Date"}>
              <Input type="date" value={otherDate} max={localToday()} onChange={(e) => setOtherDate(e.target.value)} className="w-auto" />
            </Field>
          )}
        </div>

        <Field label="Note (optional)">
          <Input value={notes} onChange={(e) => setNotes(e.target.value)} maxLength={200} />
        </Field>

        {canRepeat && (
          <div className="rounded-lg bg-stone-50 px-3 py-2">
            <label className={`${TOUCH_TARGET} flex cursor-pointer items-center gap-3 text-sm font-medium text-stone-800`}>
              <input
                type="checkbox"
                checked={monthly}
                onChange={(e) => setMonthly(e.target.checked)}
                className="h-5 w-5 flex-none accent-indigo-600"
              />
              Comes every month
            </label>
            {monthly ? (
              <div className="mt-1 pb-1">
                <label className="flex flex-wrap items-center gap-2 text-sm text-stone-600">
                  Due around day
                  <Input
                    type="number"
                    inputMode="numeric"
                    min={1}
                    max={31}
                    value={dueDay}
                    onChange={(e) => { setDueDay(e.target.value); setError(""); }}
                    className="w-20"
                  />
                </label>
                <p className="mt-1 text-xs text-stone-500">You get a reminder a week before. You type the amount each time.</p>
              </div>
            ) : running ? (
              <p className="pb-1 text-xs text-stone-500">The reminders stop when you save.</p>
            ) : null}
          </div>
        )}

        {error && <FormError>{error}</FormError>}
        <div className="flex flex-wrap items-center justify-end gap-2">
          {expense && (
            <Button
              type="button"
              variant="secondary"
              className="mr-auto text-red-700 ring-red-300 hover:bg-red-50"
              onClick={remove}
              disabled={saving}
            >
              Delete…
            </Button>
          )}
          <Button type="submit" loading={saving}>
            {saving ? "Saving…" : paise ? `Save ${formatCurrency(paise)}` : "Save"}
          </Button>
        </div>
      </form>
    </Modal>
  );
}

/** A label above buttons: a <label> around them would send every tap to the first. */
function Labelled({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div>
      <span className="mb-1 block text-[13px] font-medium text-stone-600">{label}</span>
      {children}
    </div>
  );
}
