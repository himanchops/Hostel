"use client";

import { TOUCH_TARGET } from "./touch";

/**
 * A run of short, mutually exclusive answers that wraps onto as many lines as
 * it needs: what an expense was for, where the list grows with the owner's
 * own words. SegmentedControl is for a few that fit on one line; ChoiceList
 * for answers as long as a sentence.
 */
export function ChipGroup<T extends string>({
  options,
  value,
  onChange,
  ariaLabel,
}: {
  options: readonly { value: T; label: string }[];
  value: T | null;
  onChange: (value: T) => void;
  ariaLabel?: string;
}) {
  return (
    <div role="group" aria-label={ariaLabel} className="flex flex-wrap gap-2">
      {options.map((opt) => {
        const selected = opt.value === value;
        return (
          <button
            key={opt.value}
            type="button"
            aria-pressed={selected}
            onClick={() => onChange(opt.value)}
            className={`${TOUCH_TARGET} max-w-full rounded-lg px-3 py-1.5 text-left text-sm ring-1 ring-inset transition duration-150 ease-out ${
              selected
                ? "bg-indigo-50 font-medium text-indigo-800 ring-indigo-300"
                : "bg-white text-stone-700 ring-stone-300 hover:bg-stone-50"
            }`}
          >
            {opt.label}
          </button>
        );
      })}
    </div>
  );
}
