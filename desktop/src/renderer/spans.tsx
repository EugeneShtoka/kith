// Formatting as kithd sends it (richtext's text and spans) drawn as React elements:
// never HTML. The spans' offsets are UTF-8 bytes; a JavaScript string is indexed in
// UTF-16 units, so each offset is turned into one before the text is cut.
import { create } from "@bufbuild/protobuf";
import type { ReactNode } from "react";

import { type Formatted, type Mention, type Span, SpanSchema } from "../gen/backend/v1/types_pb";
import { bareLinks } from "./links";

/**
 * utf16At is, for text, the function from a UTF-8 byte offset to the UTF-16 index of
 * the same place. An offset inside a character (kithd sends none) moves to its end.
 */
export function utf16At(text: string): (byte: bigint) => number {
  const starts: number[] = []; // the byte offset each UTF-16 index begins at
  let bytes = 0;
  for (let i = 0; i < text.length; i++) {
    starts.push(bytes);
    const c = text.charCodeAt(i);
    if (c < 0x80) {
      bytes += 1;
    } else if (c < 0x800) {
      bytes += 2;
    } else if (c >= 0xd800 && c <= 0xdbff && i + 1 < text.length) {
      starts.push(bytes); // the pair's second half: the same character
      bytes += 4;
      i++;
    } else {
      bytes += 3;
    }
  }
  return (byte) => {
    const b = Number(byte);
    if (b <= 0) {
      return 0;
    }
    if (b >= bytes) {
      return text.length;
    }
    let lo = 0;
    let hi = starts.length;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if ((starts[mid] ?? 0) < b) {
        lo = mid + 1;
      } else {
        hi = mid;
      }
    }
    return lo; // the first index at b or after: a pair's first half, never its second
  };
}

/** wrap puts piece in the elements the spans over it ask for, the link outermost. */
function wrap(piece: ReactNode, over: readonly Span[], key: number, open: (link: string) => void): ReactNode {
  const has = (f: (s: Span) => boolean) => over.some(f);
  let out = piece;
  if (has((s) => s.code)) {
    out = <code>{out}</code>;
  }
  if (has((s) => s.strike)) {
    out = <s>{out}</s>;
  }
  if (has((s) => s.underline)) {
    out = <u>{out}</u>;
  }
  if (has((s) => s.italic)) {
    out = <em>{out}</em>;
  }
  if (has((s) => s.bold)) {
    out = <strong>{out}</strong>;
  }
  const spoiler = over.find((s) => s.spoiler);
  if (spoiler !== undefined) {
    out = (
      <span className="spoiler" title={spoiler.reason || "spoiler"}>
        {out}
      </span>
    );
  }
  if (has((s) => s.heading)) {
    out = <span className="heading">{out}</span>;
  }
  if (has((s) => s.quote)) {
    out = <span className="quote">{out}</span>;
  }
  const link = over.find((s) => s.link);
  if (link !== undefined) {
    out = (
      <a
        className="link"
        href={link.href}
        title={link.href}
        onClick={(e) => {
          e.preventDefault();
          open(link.href);
        }}
      >
        {out}
      </a>
    );
  }
  return <span key={key}>{out}</span>;
}

/**
 * Pill is a person a message mentions, where the text names them (UTF-16), the class they
 * are drawn in, and kithd's name for them ("" keeps the text's).
 */
export interface Pill {
  start: number;
  end: number;
  className: string;
  name: string;
}

/**
 * pills are where text names the people mentions mention (domain.ResolveMentions' rule:
 * longest name first, each at its first place no other took), each in classOf's class
 * for them and named as kithd names them; a room's mention, and a name the text does not
 * hold, are none.
 */
export function pills(text: string, mentions: readonly Mention[], classOf: (person: string) => string): Pill[] {
  const out: Pill[] = [];
  const named = mentions.filter((m) => m.userId !== "" && m.name !== "");
  for (const m of [...named].sort((a, b) => b.name.length - a.name.length)) {
    for (let from = text.indexOf(m.name); from >= 0; from = text.indexOf(m.name, from + 1)) {
      const end = from + m.name.length;
      if (!out.some((p) => p.start < end && from < p.end)) {
        out.push({ start: from, end, className: classOf(m.userId), name: m.shownAs || m.knownAs });
        break;
      }
    }
  }
  return out;
}

/**
 * Formatted draws f: its text cut where any span or pill starts or ends, each piece in
 * its marks; a pill in its person's color, by kithd's name for them where it has one,
 * without the "@" the text names them with. A web address the sender made no link of is
 * one too; a click on a link gives it to open.
 */
export function FormattedText({
  f,
  pills = [],
  open,
}: {
  f: Formatted;
  pills?: readonly Pill[];
  open: (link: string) => void;
}): ReactNode {
  const at = utf16At(f.text);
  const spans = f.spans.map((s) => ({ span: s, start: at(s.start), end: at(s.end) })).filter((s) => s.start < s.end);
  for (const { start, end, href } of bareLinks(f.text)) {
    if (!spans.some((s) => s.span.link && start < s.end && s.start < end)) {
      spans.push({ span: create(SpanSchema, { link: true, href }), start, end });
    }
  }
  const edges = [...spans, ...pills].flatMap((s) => [s.start, s.end]);
  const cuts = [...new Set([0, f.text.length, ...edges])].sort((a, b) => a - b);
  const pieces: ReactNode[] = [];
  for (let i = 0; i + 1 < cuts.length; i++) {
    const from = cuts[i] ?? 0;
    const to = cuts[i + 1] ?? 0;
    const over = spans.filter((s) => s.start <= from && s.end >= to).map((s) => s.span);
    const pill = pills.find((p) => p.start <= from && p.end >= to);
    let text = f.text.slice(from, to);
    if (pill !== undefined && pill.name !== "") {
      // kithd's name stands for the whole of what the text calls them, drawn once.
      if (pill.start !== from) {
        continue;
      }
      text = pill.name;
    } else if (pill?.start === from && text.startsWith("@")) {
      text = text.slice(1); // shown without it; the text keeps it
    }
    const piece = over.length === 0 ? text : wrap(text, over, i, open);
    pieces.push(
      pill === undefined ? (
        piece
      ) : (
        <span key={`m${String(i)}`} className={`named ${pill.className}`}>
          {piece}
        </span>
      ),
    );
  }
  return <>{pieces}</>;
}
