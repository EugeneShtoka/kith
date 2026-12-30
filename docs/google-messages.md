# Google Messages

kith is learning to reach Google Messages directly, as Messages for web does: paired
with the Messages app on your Android phone, with no Matrix bridge. **It is being
built.** Today kith pairs, stays connected, and shows your conversations in a space
of their own (`Google Messages <name>`): the inbox, with the newest messages of each
conversation that has something new, then every message as it arrives. People with a
phone number are named by their contact name and known by the number. A message's
first picture, video, voice message or file shows as an attachment (loaded from
Google's servers when shown); any further one, and an MMS the phone has not downloaded
yet, shows as a short label (`[photo]`, `[MMS not downloaded yet]`). You can send
text, replies and files, and react. A conversation shows its picture in the desktop
window: a group its own, a one-to-one conversation the photo the phone keeps for the
contact (asked of the phone at most once a day); someone not in your contacts shows
as their initials. Each message shows its sender's, the same contact photo, in a group
too.

Older messages, from before kith was paired too, come from the phone as you scroll
back, and each conversation's history is read back in the background after kith
connects: the conversation last spoken in first, to its beginning or as many messages
as `[storage] messages_per_room` keeps, so search and the assistant see more than was
opened. The phone answers every request, so the reading back goes one page at a time
with a pause between, never holding up new messages or what you send, and waits while
the phone is not answering or Messages for web is open in another browser or a bridge
(it goes on once kith's session is the active one again). A conversation read back to
its beginning is not asked for again.

A conversation you read in kith stays read: kith keeps the read position itself,
before telling the phone, and keeps telling it until it hears. Conversations the phone
files as spam or blocked, and deleted ones, are not shown; archived ones are.
Signing out in kith (from the account's space) unpairs kith from the phone.

## Sending

A message you send goes to the phone, which sends it as the Messages app would: in an
SMS chat by SMS (or MMS), in an RCS chat by RCS. If an RCS message cannot go, the phone
falls back to SMS as its own settings say (Messages → Settings → RCS chats); a chat
that switched to end-to-end encryption is held to RCS. The message shows in kith once
the phone sends it back, and one the phone could not send ends with
`[not sent: the phone could not send it]`. Sent messages cannot be edited.

Reactions show under the message, one per person as Google Messages allows: reacting
again replaces yours, and reacting with the same emoji again takes it off. A reaction
drawn as one of Google's own pictures shows as `:custom:`. While you type, the other
person sees that you are typing (in an RCS chat).

A file you send is uploaded to Google's servers, encrypted, and the phone sends it
with your text as its caption (in an SMS chat as MMS). Files larger than 100 MB are
refused; your carrier may refuse a smaller MMS.

**SMS goes through your carrier**, which may charge for each message. Before sending a
message or a file, or scheduling with `/at` and `/in`, to a chat whose messages go as
SMS, kith asks: `y` sends, `n` keeps the draft. To send without asking:

```toml
[composer]
confirm_sms = false
```

A chat is known to send as SMS from the phone's listing (its type, or that the phone
holds it to SMS), so it asks from the first listing after kith connects. If the phone
is not answering when you send, Google keeps the message for it, and kith waits for
the phone to send it rather than sending it twice.

## Before you pair

- **The phone's Messages must use your Google account.** In Messages, tap your
  profile picture: Device pairing should offer pairing with the Google account.

- **The phone relays everything.** Messages for web has no copy of your messages of
  its own: every message goes through the phone. It has to be on and online; when it
  is not, the account says so and kith waits for it.
- **Only one Messages for web session is active at a time.** Pairing kith takes it
  over from a browser or a Matrix bridge, and opening Messages for web in a browser
  (or a bridge reconnecting) takes it back; the account then says another session is
  active. Pair kith here or use a bridge, not both.
- **Google does not offer this to third-party apps.** kith uses the same unofficial
  route as the Matrix bridge mautrix-gmessages. The risk is yours to take.

## Setting up

Inside kith, `:login gmessages` asks what to call the phone, writes it into the
config, and pairs it. From a shell, `kith login gmessages` does the same.

kith pairs with the Google account the phone's Messages uses (Google discontinued
pairing by QR code).

In the [desktop window](desktop.md#accounts), press **Sign in in a window** and sign in to
that account: kith reads what it needs once you have, Google's security check (below)
included, and nothing is copied. If Google refuses to sign you in there ("This browser or
app may not be secure"), close the window and paste the cookies as follows.

Everywhere else, in a browser, sign in at
<https://messages.google.com/web> with that account, open the developer tools (F12) →
Network, reload, pick any request to `messages.google.com`, and copy the value of
the **Cookie** request header. Paste it at kith's prompt. The phone then asks you to
confirm the pairing: tap the emoji kith shows. The cookies sign in to your Google
account, so kith keeps them only in the system keyring.

The config holds only the name:

```toml
[[gmessages.account]]
name = "phone"
```

`kith login gmessages phone` pairs that account again.

## Google's security check

Google may ask for a security check that only a browser can run before it lets kith
pair. kith then asks for it after the cookies. In the same browser, signed in with the
same account, open <https://messages.google.com/web/config>, then the developer tools
(F12) → Console. Paste this script and press Enter (Chrome asks you to type
`allow pasting` the first time):

```js
copy((await (async () => {
  if (location.hostname !== "messages.google.com") {
    return new Promise(() => {})
  }
  const finish = (value) => ({ botguard_token: JSON.stringify(value) })
  const mint = async () => {
    let config
    if (location.pathname === "/web/config") {
      try {
        config = JSON.parse(document.body.innerText)
      } catch {}
    }
    if (!config) {
      config = await (await fetch("/web/config", { credentials: "include" })).json()
    }
    const email = config[4]?.[1]
    const requestKey = config[3]?.[0]?.find((flag) => flag[0] === "E7HgEf")?.[1]?.[2]
    if (!email || !requestKey) {
      return finish({ error: "missing email or request key in config" })
    }
    const createResp = await fetch("https://waa-pa.googleapis.com/$rpc/google.internal.waa.v1.Waa/Create", {
      method: "POST",
      headers: {
        "Content-Type": "application/json+protobuf",
        "X-Goog-Api-Key": "AIzaSyBGb5fGAyC-pRcRU6MUHb__b_vKha71HRE",
        "X-User-Agent": "grpc-web-javascript/0.1",
      },
      body: JSON.stringify([requestKey]),
    })
    const created = await createResp.json()
    let challenge = created[0]
    if (!challenge && created[1]) {
      const shifted = Uint8Array.from(atob(created[1]), (c) => (c.charCodeAt(0) + 97) & 0xff)
      challenge = JSON.parse(new TextDecoder().decode(shifted))
    }
    const scriptURL = challenge?.[2]?.[3]
    const program = challenge?.[4]
    const globalName = challenge?.[5]
    if (!scriptURL || !program || !globalName) {
      return finish({ error: `unexpected Waa/Create response (status ${createResp.status})` })
    }
    if (!globalThis[globalName]) {
      const src = new URL(scriptURL, "https://www.google.com").href
      const policy = globalThis.trustedTypes?.createPolicy("botguard-js-src", { createScriptURL: () => src })
      await new Promise((resolve, reject) => {
        const script = document.createElement("script")
        script.src = policy ? policy.createScriptURL(src) : src
        script.onload = resolve
        script.onerror = () => reject(new Error("failed to load BotGuard interpreter"))
        ;(document.head || document.documentElement).appendChild(script)
      })
    }
    const snapshot = await new Promise((resolve) => {
      globalThis[globalName].a(program, resolve, true, undefined, () => {}, [[], []], undefined, false, [() => {}, () => {}, () => {}, () => {}])
    })
    const salt = crypto.randomUUID().toUpperCase()
    const hash = async (value) => Array.from(
      new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(value + salt))),
      (b) => b.toString(16).padStart(2, "0"),
    ).join("")
    const bindings = { selfId: await hash(email), salt: await hash("") }
    const token = await new Promise((resolve) => snapshot(resolve, [bindings]))
    const uaData = navigator.userAgentData
    return finish({
      token,
      salt,
      user_agent: navigator.userAgent,
      sec_ch_ua: uaData?.brands.map((b) => `"${b.brand}";v="${b.version}"`).join(", "),
      sec_ch_ua_mobile: uaData ? (uaData.mobile ? "?1" : "?0") : undefined,
      sec_ch_ua_platform: uaData?.platform ? `"${uaData.platform}"` : undefined,
    })
  }
  const timeout = new Promise((resolve) => setTimeout(() => resolve(finish({ error: "timed out" })), 25000))
  return Promise.race([mint().catch((err) => finish({ error: String(err) })), timeout])
})()).botguard_token)
```

Within half a minute it copies one line of JSON to the clipboard: paste that at kith's
prompt. If Google refuses the pairing even then, open Messages on the phone and try
again later.

## When the pairing ends

kith keeps the pairing in the system keyring and saves it again whenever Google
refreshes it. Unpairing from the phone (Messages → Device pairing), or signing the
Google account out, ends it: the account shows as not paired, and
`kith login gmessages <name>` pairs it again.
