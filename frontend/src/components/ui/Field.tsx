"use client";

import { TOUCH_TARGET } from "./touch";

/** Shared control surface, so every input on every page focuses identically. */
const CONTROL =
  "block w-full rounded-lg border border-stone-300 bg-white px-3 py-2 text-sm text-stone-900 outline-none transition duration-150 ease-out placeholder:text-stone-400 focus:border-indigo-500 focus:ring-2 focus:ring-indigo-200 disabled:bg-stone-50 disabled:text-stone-400 " + TOUCH_TARGET;

/**
 * Merges a caller's className over the base.
 *
 * Tailwind resolves conflicts by CSS source order, not by the order classes
 * appear in the attribute — so `w-full` in the base beat every `w-32` a caller
 * passed, silently, for three phases. Rather than add a class-merge dependency
 * for one conflict, drop the base width when the caller specifies their own.
 * `max-w-*` doesn't conflict, so it isn't matched here.
 */
function control(className: string): string {
  const callerSetsWidth = /(^|\s)w-/.test(className);
  const base = callerSetsWidth ? CONTROL.replace("w-full ", "") : CONTROL;
  return `${base} ${className}`.trim();
}

// ComponentProps rather than InputHTMLAttributes so a ref reaches the
// <input> (React 19 passes it as a prop): a form that finds a problem moves
// focus to the field it is about.
export function Input({
  className = "",
  ...props
}: React.ComponentProps<"input">) {
  return <input {...props} className={control(className)} />;
}

export function Textarea({
  className = "",
  ...props
}: React.TextareaHTMLAttributes<HTMLTextAreaElement>) {
  return <textarea {...props} className={control(className)} />;
}

export function Select({
  className = "",
  children,
  ...props
}: React.SelectHTMLAttributes<HTMLSelectElement>) {
  return (
    <select {...props} className={control(className)}>
      {children}
    </select>
  );
}

/**
 * File picker — same box as the other controls, with a styled browse button.
 * Forms use `FileField`, which also reads the file; this is only its box.
 */
export function FileInput({
  className = "",
  ...props
}: React.InputHTMLAttributes<HTMLInputElement>) {
  return (
    <input
      {...props}
      type="file"
      className={`block w-full rounded-lg border border-stone-300 bg-white px-3 py-1.5 text-sm text-stone-500 outline-none transition duration-150 ease-out file:mr-3 file:rounded file:border-0 file:bg-indigo-50 file:px-3 file:py-1 file:text-xs file:font-semibold file:text-indigo-700 pointer-coarse:py-2.5 focus:border-indigo-500 focus:ring-2 focus:ring-indigo-200 ${className}`.trim()}
    />
  );
}

/**
 * Label + control + error, as one unit. The label wraps the control rather
 * than using htmlFor/id so that callers never have to invent ids — clicking
 * the label still focuses the input.
 */
export function Field({
  label,
  error,
  hint,
  required,
  className = "",
  children,
}: {
  label?: React.ReactNode;
  error?: string;
  hint?: React.ReactNode;
  required?: boolean;
  className?: string;
  children: React.ReactNode;
}) {
  return (
    <label className={`block ${className}`.trim()}>
      {label && (
        <span className="mb-1 block text-[13px] font-medium text-stone-600">
          {label}
          {required && <span className="ml-0.5 text-red-500">*</span>}
        </span>
      )}
      {children}
      {error && <span className="mt-1 block text-[13px] text-red-600">{error}</span>}
      {hint && !error && <span className="mt-1 block text-[13px] text-stone-400">{hint}</span>}
    </label>
  );
}

/** Inline form-level error banner — the one used above form bodies. */
export function FormError({ children }: { children: React.ReactNode }) {
  if (!children) return null;
  return (
    <div className="rounded-lg bg-red-50 px-4 py-2 text-sm text-red-700 ring-1 ring-red-100">
      {children}
    </div>
  );
}
