# Trying kith on Windows

An early build for 64-bit Windows 10 or 11: the [Gio window](../cmd/kith-gio/README.md),
the terminal client and the daemon, in one installer. It is not part of a release yet.

## Get the installer

Each merge to main builds `kith-setup.exe` in CI and keeps it as that run's
`kith-windows-installer` artifact for 90 days. The newest:

```sh
gh run download -n kith-windows-installer \
  "$(gh run list -w windows.yml -b main -e push -s success -L1 --json databaseId -q '.[0].databaseId')"
```

To build it yourself, on Linux or macOS with [NSIS](https://nsis.sourceforge.io)
(`makensis`; the package is `nsis`):

```sh
make windows-installer   # kith-setup.exe
```

## Install it

Run `kith-setup.exe`. It is not signed, so SmartScreen warns: choose **More info**, then
**Run anyway**. It installs for your user alone, with no administrator, into
`%LOCALAPPDATA%\Programs\kith`, and adds two entries to the Start menu:

- **kith**, the window.
- **kith (terminal)**, the terminal client. The prompt stays open when you leave it, and
  `kith login`, `kith join` and the [other commands](cli.md) run there.

**Start kithd at login** is ticked: the window needs the daemon running and does not start
it. The terminal client does, so open that first after installing: it writes the config
and starts kithd, and you log in there.

A newer installer goes over the old one, closing kith first. Uninstall it in Windows'
Settings; your config, history and keys stay (`%LOCALAPPDATA%\kith` and the Credential
Manager).

## Videos and voice notes

They play in the window, in their message, through [mpv](https://mpv.io), which the
installer does not carry. `mpv.exe` must be on your `PATH`; `scoop install extras/mpv`
puts it there.

## What it lacks

- **Notifications.** They are sent over D-Bus. Use `[notifications] command` to run your
  own script instead.
- **The file chooser**, so the window cannot attach a file or export to a folder.
- **Pasting pictures and copied files**, the tray icon, and following Windows' light or
  dark mode.
- **Voice notes in the terminal client.** The window plays them.
- **`matrix:`, `tg:`, `whatsapp:` and `sgnl:` links** opening in kith.
- **Signal**: the `kith-signal` helper is built for Linux only.
