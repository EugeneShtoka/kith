import { EventEmitter } from "node:events";

import { create } from "@bufbuild/protobuf";
import type { WebContents } from "electron";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { type LoginPage, LoginPageSchema } from "../gen/backend/v1/services_pb";
import { SignIns } from "./signin";

// Electron's windows and sessions as signin.ts uses them: a session's cookies are what a
// test puts there, and a page finishes loading when it says so.
const electron = vi.hoisted(() => ({ windows: [] as unknown[], sessions: new Map<string, unknown>() }));

class FakeSession extends EventEmitter {
  jar: Record<string, string> = {};
  readonly cookies = {
    get: () => Promise.resolve(Object.entries(this.jar).map(([name, value]) => ({ name, value }))),
  };
  readonly setPermissionRequestHandler = vi.fn();
  readonly setPermissionCheckHandler = vi.fn();
  clearStorageData(): Promise<void> {
    this.jar = {};
    return Promise.resolve();
  }
}

class FakeWindow extends EventEmitter {
  url = "";
  shown = false;
  title = "";
  private destroyed = false;
  readonly webContents: EventEmitter;

  constructor(options: { webPreferences: { session: FakeSession } }) {
    super();
    this.webContents = Object.assign(new EventEmitter(), {
      session: options.webPreferences.session,
      getURL: () => this.url,
      loadURL: (url: string) => {
        this.url = url;
        return Promise.resolve();
      },
      executeJavaScript: (script: string) => Promise.resolve(script === "nothing" ? undefined : `ran ${script}`),
    });
    electron.windows.push(this);
  }
  show(): void {
    this.shown = true;
  }
  setTitle(title: string): void {
    this.title = title;
  }
  isDestroyed(): boolean {
    return this.destroyed;
  }
  destroy(): void {
    this.destroyed = true;
    this.emit("closed");
  }
}

vi.mock("electron", () => ({
  BrowserWindow: function (options: { webPreferences: { session: FakeSession } }) {
    return new FakeWindow(options);
  },
  session: {
    fromPartition: (name: string) => {
      const own = electron.sessions.get(name) ?? new FakeSession();
      electron.sessions.set(name, own);
      return own;
    },
  },
}));

const settle = () => new Promise((resolve) => setImmediate(resolve));

const page = (script = ""): LoginPage =>
  create(LoginPageSchema, {
    open: "https://accounts.test/in",
    at: "https://messages.test/config",
    cookies: ["SID", "OSID"],
    script,
  });

describe("a login's sign-in window", () => {
  let signIns: SignIns;
  beforeEach(() => {
    electron.windows.length = 0;
    electron.sessions.clear();
    signIns = new SignIns();
  });

  const last = () => electron.windows.at(-1) as FakeWindow;
  const jar = (login: string) => electron.sessions.get(`sign-in-${login}`) as FakeSession;
  /** land has the window's page arrive at url. */
  const land = async (url: string) => {
    last().url = url;
    last().webContents.emit("did-navigate", {}, url);
    last().webContents.emit("did-finish-load");
    await settle();
  };

  it("answers the cookies once the person is signed in at the page, not before", async () => {
    const read = signIns.read("l1", page());
    await settle();
    expect(last().url).toBe("https://accounts.test/in");
    expect(last().shown).toBe(false);
    await land("https://accounts.test/in");
    expect(last().shown).toBe(true);
    expect(last().title).toContain("accounts.test");
    jar("l1").jar = { SID: "s", OSID: "o", other: "x" };
    await land("https://accounts.test/consent"); // every cookie, but not at the page yet
    expect(last().isDestroyed()).toBe(false);
    jar("l1").jar = { SID: "s" };
    await land("https://messages.test/config"); // at the page, not signed in to it
    expect(last().isDestroyed()).toBe(false);
    jar("l1").jar = { SID: "s", OSID: "o", other: "x" };
    await land("https://messages.test/config");
    expect(await read).toBe("SID=s; OSID=o; other=x");
    expect(last().isDestroyed()).toBe(true);
  });

  it("runs a later page's script unseen where the person is signed in, and asks for cookies again afresh", async () => {
    void signIns.read("l1", page());
    await settle();
    jar("l1").jar = { SID: "s", OSID: "o" };
    await land("https://messages.test/config");
    const read = signIns.read("l1", page("check()"));
    await settle();
    expect(last().url).toBe("https://messages.test/config");
    await land("https://messages.test/config");
    expect(await read).toBe("ran check()");
    expect(last().shown).toBe(false);

    const nothing = signIns.read("l1", page("nothing"));
    const refused = expect(nothing).rejects.toThrow("answered nothing");
    await settle();
    await land("https://messages.test/config");
    await refused;

    void signIns.read("l1", page()); // the cookies were refused
    await settle();
    expect(last().url).toBe("https://accounts.test/in");
    expect(jar("l1").jar).toEqual({});
  });

  it("answers nothing once closed, by the person or the login's end, which forgets the sign-in", async () => {
    const closed = signIns.read("l1", page());
    await settle();
    last().destroy();
    expect(await closed).toBeUndefined();

    const ended = signIns.read("l1", page("check()"));
    signIns.end("l1"); // before the page began to load
    expect(await ended).toBeUndefined();
    expect(last().url).toBe("");

    void signIns.read("l1", page());
    await settle();
    jar("l1").jar = { SID: "s" };
    signIns.end("l1");
    expect(last().isDestroyed()).toBe(true);
    expect(jar("l1").jar).toEqual({});
    signIns.end("l1");
    signIns.end("never opened");
  });

  it("says a page did not load, unless another load took its place", async () => {
    const read = signIns.read("l1", page());
    const refused = expect(read).rejects.toThrow("accounts.test did not load: ERR_NAME_NOT_RESOLVED");
    await settle();
    const fail = (code: number, main: boolean) =>
      last().webContents.emit("did-fail-load", {}, code, "ERR_NAME_NOT_RESOLVED", "https://accounts.test/in", main);
    fail(-3, true);
    fail(-105, false);
    expect(last().isDestroyed()).toBe(false);
    fail(-105, true);
    await refused;
    expect(last().isDestroyed()).toBe(true);
  });

  it("lets only a sign-in window navigate, over https", async () => {
    void signIns.read("l1", page());
    await settle();
    const own = last().webContents as unknown as WebContents;
    const window = { session: new FakeSession() } as unknown as WebContents;
    expect(signIns.mayGo(own, "https://accounts.test/next")).toBe(true);
    expect(signIns.mayGo(own, "http://accounts.test/next")).toBe(false);
    expect(signIns.mayGo(own, "file:///etc/passwd")).toBe(false);
    expect(signIns.mayGo(window, "https://accounts.test/next")).toBe(false);
  });
});
