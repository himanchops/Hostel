"use client";

import { TOUCH_TARGET } from "./touch";

/**
 * A small run of mutually exclusive options — the Insights range picker.
 *
 * Extracted rather than written inline on the page: the selected segment is a
 * white surface on a stone track, which is the same `ring-stone-200` recipe
 * Card owns, and pages are not allowed to hand-roll that (see CLAUDE.md). If a
 * second screen needs a range picker it should look identical for free.
 *
 * The segments share out the track's spare width. Where the track is a form
 * field's full width, content-sized segments left a run of empty grey after
 * the last one, which read as a missing option (Oct 2026).
 *
 * A segment starts at its label's width and never shrinks below it
 * (`basis-auto shrink-0`). It was `flex-1` until Dec 2026, which starts every
 * segment at zero; under touch TOUCH_TARGET's 44px min-width then replaced the
 * "no narrower than the text" floor, and on an iPad "Another day" spilled out
 * of its button. A mouse never saw it, because the 44px is touch-only.
 */
export function SegmentedControl<T extends string | number>({
  options,
  value,
  onChange,
  ariaLabel,
}: {
  options: readonly { value: T; label: string }[];
  /** null selects nothing, for a choice that must be made, not defaulted. */
  value: T | null;
  onChange: (value: T) => void;
  ariaLabel?: string;
}) {
  return (
    <div role="group" aria-label={ariaLabel} className="flex gap-1 rounded-lg bg-stone-100 p-1">
      {options.map((opt) => {
        const selected = opt.value === value;
        return (
          <button
            key={String(opt.value)}
            type="button"
            aria-pressed={selected}
            onClick={() => onChange(opt.value)}
            className={`${TOUCH_TARGET} grow shrink-0 basis-auto whitespace-nowrap rounded-md px-2.5 py-1 text-xs font-medium transition duration-150 ease-out ${
              selected
                ? "bg-white text-stone-900 ring-1 ring-stone-200"
                : "text-stone-500 hover:text-stone-800"
            }`}
          >
            {opt.label}
          </button>
        );
      })}
    </div>
  );
}
