"use client";

import { useEffect, useRef, useState } from "react";
import { pickFile } from "@/lib/pickFile";
import { Field, FileInput } from "./Field";

/**
 * A labelled file picker, and the only one a form may use.
 *
 * `onChange` gets a copy that is already read and shrunk (`pickFile`), ready
 * to upload, never the browser's own File: that one can stop being readable
 * before the form is sent. A file that can't be opened says so here and
 * empties the box, so nobody submits one that is going to fail.
 */
export function FileField({
  label,
  accept,
  hint,
  error,
  required,
  onChange,
}: {
  label: React.ReactNode;
  accept: string;
  hint?: string;
  error?: string;
  required?: boolean;
  onChange: (file: File | null) => void;
}) {
  const [reading, setReading] = useState(false);
  const [problem, setProblem] = useState("");
  // Only the latest choice counts, and none once the field is gone: a slow
  // read must not hand a closed form's file to the next one.
  const latest = useRef(0);
  useEffect(() => () => { latest.current++; }, []);

  async function choose(input: HTMLInputElement) {
    const run = ++latest.current;
    const chosen = input.files?.[0];
    setProblem("");
    // Whatever was here before is no longer what they chose.
    onChange(null);
    if (!chosen) {
      input.setCustomValidity("");
      setReading(false);
      return;
    }

    // The browser holds the form back at this field until the file is read,
    // so a quick submit can't leave without it.
    input.setCustomValidity("Still opening this file. Try again in a moment.");
    setReading(true);
    const picked = await pickFile(chosen);
    if (run !== latest.current) return;
    input.setCustomValidity("");
    setReading(false);
    if ("error" in picked) {
      input.value = "";
      setProblem(picked.error);
    } else {
      onChange(picked.file);
    }
  }

  return (
    <Field label={label} required={required} error={problem || error} hint={reading ? "Opening…" : hint}>
      <FileInput accept={accept} required={required} onChange={(e) => void choose(e.currentTarget)} />
    </Field>
  );
}
