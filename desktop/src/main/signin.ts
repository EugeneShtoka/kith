// The windows a login's page opens in (LoginPage: Google's sign-in, for Google Messages):
// the person signs in there, and main reads the answer, the cookies a page's script cannot
// see included. Each login has a session of its own, in memory alone, cleared as the login
// ends. The page holds no preload and reaches nothing of kith; see SECURITY.md.
import { BrowserWindow, type Session, session, type WebContents } from "electron";

import type { LoginPage } from "../gen/backend/v1/services_pb";

/** Chromium's code for a load another one took the place of. */
const aborted = -3;

export class SignIns {
  private readonly open = new Map<string, { session: Session; window: BrowserWindow }>();

  /** mayGo is whether contents, a sign-in window's, may navigate to url: the web's pages, over https. */
  mayGo(contents: WebContents, url: string): boolean {
    return url.startsWith("https://") && [...this.open.values()].some((o) => o.session === contents.session);
  }

  /**
   * read is login's answer from page, in a window shown only once the person has something
   * to do there; undefined when the window was closed first (by the person, or end).
   */
  async read(login: string, page: LoginPage): Promise<string | undefined> {
    close(this.open.get(login)?.window);
    const own = session.fromPartition(`sign-in-${login}`);
    own.setPermissionRequestHandler((_contents, _permission, answer) => {
      answer(false);
    });
    own.setPermissionCheckHandler(() => false);
    own.removeAllListeners("will-download");
    own.on("will-download", (event) => {
      event.preventDefault();
    });
    const window = new BrowserWindow({
      width: 520,
      height: 720,
      show: false,
      webPreferences: { session: own, contextIsolation: true, sandbox: true, nodeIntegration: false },
    });
    this.open.set(login, { session: own, window });
    const contents = window.webContents;
    // No address bar: the title says whose page takes the password.
    window.on("page-title-updated", (event) => {
      event.preventDefault();
    });
    contents.on("did-navigate", (_event, url) => {
      window.setTitle(`${new URL(url).host} — sign in for kith`);
    });
    const answer = new Promise<string | undefined>((resolve, reject) => {
      window.on("closed", () => {
        resolve(undefined);
      });
      contents.on("did-finish-load", () => {
        answerAt(contents, page).then((value) => {
          if (window.isDestroyed()) {
            return;
          }
          if (value === undefined) {
            window.show();
            return;
          }
          resolve(value);
          window.destroy();
        }, failed);
      });
      contents.on("did-fail-load", (_event, code, description, url, isMainFrame) => {
        if (isMainFrame && code !== aborted) {
          failed(new Error(`${URL.canParse(url) ? new URL(url).host : "the page"} did not load: ${description}`));
        }
      });
      const failed = (err: unknown) => {
        reject(err instanceof Error ? err : new Error(String(err)));
        close(window);
      };
    });
    if (page.script === "") {
      await own.clearStorageData(); // cookies asked again were refused: the person signs in afresh
    }
    const signedIn = await has(own, page);
    if (!window.isDestroyed()) {
      contents.loadURL(signedIn ? page.at : page.open).catch(() => undefined); // did-fail-load says why
    }
    return answer;
  }

  /** end closes login's window and forgets who signed in there. */
  end(login: string): void {
    const open = this.open.get(login);
    if (open === undefined) {
      return;
    }
    this.open.delete(login);
    close(open.window);
    void open.session.clearStorageData();
  }
}

/** close closes window, if it is open. */
function close(window: BrowserWindow | undefined): void {
  if (window !== undefined && !window.isDestroyed()) {
    window.destroy();
  }
}

/** has is whether the session holds every cookie page's site gives a person signed in. */
async function has(own: Session, page: LoginPage): Promise<boolean> {
  const names = new Set((await own.cookies.get({ url: page.at })).map((c) => c.name));
  return page.cookies.every((name) => names.has(name));
}

/** answerAt is page's answer, once contents is at its site, signed in; undefined before. */
async function answerAt(contents: WebContents, page: LoginPage): Promise<string | undefined> {
  if (new URL(contents.getURL()).origin !== new URL(page.at).origin || !(await has(contents.session, page))) {
    return undefined;
  }
  if (page.script !== "") {
    const value: unknown = await contents.executeJavaScript(page.script);
    if (typeof value !== "string") {
      throw new Error("the page's script answered nothing");
    }
    return value;
  }
  const cookies = await contents.session.cookies.get({ url: page.at });
  return cookies.map((c) => `${c.name}=${c.value}`).join("; ");
}
