// The rail is kithd's (Rail): the rows it built for the window's profile, each with its
// rooms, and every room it judged. The window draws the rows, keeps its place among them
// as they change, and lists the rooms of the row it is on.
import type { RailResponse, RailRow } from "../gen/backend/v1/services_pb";
import type { Room, Unread } from "../gen/backend/v1/types_pb";
import { unreadOf } from "./rooms";

/** A row across rails: its key, and for a space's row the space (two can share a name). */
export interface RowRef {
  key: string;
  space: string;
}

/**
 * namesRow: a home entry (space:, tag:, place:) names row, as domain.NamesHome holds:
 * space: a space's name, tag: a tag's, place: either, or the row's label; case ignored.
 */
export function namesRow(entry: string, row: RailRow): boolean {
  return namesHome(entry, row.key, row.label);
}

/** namesHome: a home entry names home (a space's name, or tag:<name>), its row labeled label (domain.NamesHome). */
export function namesHome(entry: string, home: string, label: string): boolean {
  const m = /^\s*(space|tag|place):(.*)$/i.exec(entry);
  const want = m?.[2]?.trim().toLowerCase() ?? "";
  if (m === null || want === "") {
    return false;
  }
  const tag = /^\s*tag:(.*)$/i.exec(home);
  const name = (tag?.[1] ?? home).trim().toLowerCase();
  switch (m[1]?.toLowerCase()) {
    case "space":
      return tag === null && name === want;
    case "tag":
      return tag !== null && name === want;
  }
  return name === want || label.trim().toLowerCase() === want;
}

export function refOf(row: RailRow | undefined): RowRef | undefined {
  return row === undefined ? undefined : { key: row.key, space: row.space };
}

/**
 * named is rooms under the names you gave them ([[display.name]]), as the rail serves
 * them, in place of their own; rooms the rail names none of are as they were.
 */
export function named(rooms: readonly Room[], rail: RailResponse | undefined): readonly Room[] {
  const names = new Map((rail?.rooms ?? []).filter((r) => r.name !== "").map((r) => [r.facts?.id ?? "", r.name]));
  return rooms.map((r) => {
    const name = names.get(r.id);
    return name === undefined ? r : { ...r, name };
  });
}

/** later: got may replace held, a rail served no earlier (an answer overtaken arrives late). */
export function later(held: RailResponse | undefined, got: RailResponse): boolean {
  return held === undefined || got.revision >= held.revision;
}

/**
 * placed is where the window is on rows: the row it was on, found by key and space, or,
 * gone, the row now in its place (at), the last when the rail grew shorter.
 */
export function placed(rows: readonly RailRow[], was: RowRef | undefined, at: number): number {
  const same = rows.findIndex((r) => was !== undefined && r.key === was.key && r.space === was.space);
  if (same >= 0) {
    return same;
  }
  return rows.length === 0 ? -1 : Math.min(Math.max(at, 0), rows.length - 1);
}

/**
 * listed is rooms as the row lists them: those it holds, and the room open when the rail
 * does not know it (a chat newer than the rail) or the row is a sticky tag's (read, it
 * leaves Unread), so it stays where the person is until they move off it or the rail has
 * left the row since it was opened (left). With no rail yet, none: the rooms would be drawn, their pictures fetched, only to be shuffled into
 * rows once it comes.
 */
export function listed(
  rooms: readonly Room[],
  rail: RailResponse | undefined,
  row: number,
  open: string,
  left: boolean,
): Room[] {
  if (rail === undefined) {
    return [];
  }
  const holds = new Set(rail.rows[row]?.rooms ?? []);
  const kept = (rail.rows[row]?.sticky === true && !left) || !rail.rooms.some((r) => r.facts?.id === open);
  return rooms.filter((r) => holds.has(r.id) || (r.id === open && kept));
}

/** silencedRooms is the rooms a silent tag holds (Archived), as kithd judged them. */
export function silencedRooms(rail: RailResponse | undefined): ReadonlySet<string> {
  return new Set((rail?.rooms ?? []).filter((r) => r.silenced).map((r) => r.facts?.id ?? ""));
}

/**
 * rowUnread is what a row's badge counts: its rooms' unread, and whether any mentions.
 * A room a silent tag holds counts toward no row, as in the terminal.
 */
export function rowUnread(
  row: RailRow,
  unread: ReadonlyMap<string, Unread>,
  silenced: ReadonlySet<string>,
): { count: number; mentions: number } {
  let count = 0;
  let mentions = 0;
  for (const id of new Set(row.rooms)) {
    if (silenced.has(id)) {
      continue;
    }
    const u = unreadOf(unread.get(id));
    count += u.count;
    mentions += u.mentions;
  }
  return { count, mentions };
}
