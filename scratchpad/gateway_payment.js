const express = require("express")
const Database = require("better-sqlite3")
const bodyParser = require("body-parser")
const crypto = require("crypto")
const Zibal = require("zibal")

const app = express()
const port = 3334

// The public origin of this service. Everything the buyer is redirected to
// must carry the scheme explicitly: catroom.ir is served over HTTPS at the
// nginx layer, so a bare "http://" link bounces the browser (and the bank)
// through a redirect the webview is allowed to refuse.
const DOMAIN = "https://catroom.ir/payment"

const zibal = new Zibal({
  merchant: "683c24dba45c72000a7bfbe1", // Your IPG's Merchant Id (You Can Get it From Zibal's Dashboard)
  callbackUrl: `${DOMAIN}/callback` // The URL Where User will be Redirected to After Payment
})

// A Zibal session (the trackId behind /start/<trackId>) is only good for a
// short while. After that the bank page rejects the buyer with an expiry
// error, and the order does too — forever, because the old code kept reusing
// the stored trackId and never looked at its age. Fifteen minutes matches
// Zibal's own session lifetime with a little slack; past it a payment gets a
// fresh session instead of a dead link.
const SESSION_TTL_MS = 15 * 60 * 1000

app.use(bodyParser.json())
app.use(bodyParser.urlencoded({ extended: true }))

// logger
app.use((req, res, next) => {
  console.log(`[${new Date().toISOString()}] ${req.method} ${req.url}`)
  next()
})

// database
const db = new Database("payments.db")

db.prepare(`
CREATE TABLE IF NOT EXISTS payments(
id INTEGER PRIMARY KEY AUTOINCREMENT,
paymentId TEXT UNIQUE,
orderId TEXT,
amount INTEGER,
trackId TEXT,
status TEXT,
callbackUrl TEXT,
notifyUrl TEXT,
createdAt DATETIME DEFAULT CURRENT_TIMESTAMP
)
`).run()

// Columns added after the first deploy. trackedAt is when the current Zibal
// session was created (the expiry clock), verifiedAt the first successful
// zibal verify so a second verify can answer "already settled" instead of
// failing. ALTER TABLE is idempotent enough here: the error a repeated add
// raises is the only failure tolerated.
for (const statement of [
  "ALTER TABLE payments ADD COLUMN trackedAt INTEGER",
  "ALTER TABLE payments ADD COLUMN verifiedAt INTEGER",
  "ALTER TABLE payments ADD COLUMN verifyRefId TEXT",
  "ALTER TABLE payments ADD COLUMN notifyUrl TEXT",
]) {
  try { db.prepare(statement).run() } catch (_) {}
}

function paymentByPaymentID(paymentId) {
  return db.prepare(`SELECT * FROM payments WHERE paymentId=?`).get(paymentId)
}

function paymentByOrderID(orderId) {
  return db.prepare(`SELECT * FROM payments WHERE orderId=?`).get(orderId)
}

function isSessionFresh(payment) {
  if (!payment || !payment.trackId) return false
  const startedAt = Number(payment.trackedAt || 0)
  // Rows written before trackedAt existed have no clock; treat them as stale
  // so they get a fresh session once rather than staying broken forever.
  if (!startedAt) return false
  return Date.now() - startedAt < SESSION_TTL_MS
}

function markVerified(paymentId, trackId, refId) {
  // status guard + changes check: re-probes of a settled return URL must not
  // re-push the caller's hook.
  const info = db.prepare(`
UPDATE payments SET status='verified', trackId=?, verifiedAt=strftime('%s','now'), verifyRefId=?
WHERE paymentId=? AND status!='verified'
`).run(String(trackId || ""), String(refId || ""), paymentId)
  if (info.changes > 0) notifyCaller(paymentByPaymentID(paymentId), "verified")
}

// markFailedPayment flips a row to failed and tells the caller app. The raw
// UPDATE used to do this everywhere; keeping the push in one place means a
// bank cancel and a failed verify both reach the caller. A verified row is
// never failed, and the push fires only on the actual transition.
function markFailedPayment(paymentId) {
  const info = db.prepare(`
UPDATE payments SET status='failed' WHERE paymentId=? AND status!='failed' AND status!='verified'
`).run(paymentId)
  if (info.changes > 0) notifyCaller(paymentByPaymentID(paymentId), "failed")
}

// Server-to-server push to the caller app (e.g. sadbot's /gateway-hook), so
// settlement does not depend on the buyer's browser landing back on their
// callback. Fire-and-forget: a lost push is covered by the caller's own
// verify polling and this service's /api/verify.
function notifyCaller(payment, event) {
  const url = (payment && payment.notifyUrl || "").trim()
  if (!url) return
  const body = {
    event,
    status: event,
    orderId: payment.orderId,
    paymentId: payment.paymentId,
    trackId: payment.trackId || "",
    amount: payment.amount,
    refId: payment.verifyRefId || ""
  }
  fetch(url, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify(body),
    signal: AbortSignal.timeout(8000)
  }).then(r => {
    if (!r.ok) console.log("notify caller:", event, url, "HTTP", r.status)
  }).catch(err => console.log("notify caller failed:", event, url, err.message))
}

// --------------------------------
// آدرس بازگشت
// --------------------------------

// Every caller may pass its own callbackUrl. Two different callbacks live in
// that one field and must not be conflated:
//
//   • the BANK callback is where Zibal sends the buyer's browser. Zibal only
//     accepts one under catroom.ir (error 106 «آدرس callbackUrl باید مرتبط با
//     catroom.ir باشد»), so a caller URL on another host (e.g. an app on
//     tfess.co.ir) must never be handed to the bank — doing so failed every
//     session with 106 and the buyer landed on «پرداخت انجام نشد».
//   • the CALLER callback is where the buyer must finally land — but only
//     when it is itself under catroom.ir. For callers on other hosts (e.g.
//     the bot panel) the buyer only ever sees this service's result page:
//     their domain must not appear in the buyer's browser. Their settlement
//     arrives over the notify hook instead.
//
// A caller that IS on catroom.ir (telesrv's checkout) keeps its URL as the
// bank callback — a form issued by one telesrv can only be settled by that
// same process — and this service's /callback handles everyone else.
const SERVICE_CALLBACK = `${DOMAIN}/callback`

function isCatroomHost(raw) {
  try {
    const host = new URL(raw).hostname
    return host === "catroom.ir" || host.endsWith(".catroom.ir")
  } catch (_) {
    return false
  }
}

// What Zibal is allowed to call back — always under catroom.ir. For callers
// hosted elsewhere this is a clean path under this service instead of the bare
// /callback query-string URL: the buyer's address bar ends up on
// /checkout/return/{orderId}, then the pretty result page.
function bankCallbackUrl(payment) {
  const stored = (payment.callbackUrl || "").trim()
  if (stored && isCatroomHost(stored)) {
    try {
      const url = new URL(stored)
      if (payment.trackId) url.searchParams.set("trackId", String(payment.trackId))
      return url.toString()
    } catch (_) {}
  }
  return bankReturnUrl(payment)
}

function bankReturnUrl(payment) {
  if (payment && payment.orderId) {
    return `${DOMAIN}/checkout/return/${encodeURIComponent(String(payment.orderId))}`
  }
  return SERVICE_CALLBACK
}

// Where the buyer is sent after this service settles the payment: the caller's
// own URL with the live trackId appended (the caller's verify endpoint needs an
// identifier it can look the order up by, and a callback that arrives without
// one is the "order not found / link expired" the buyer used to see).
function callerCallbackUrl(payment) {
  const stored = (payment.callbackUrl || "").trim()
  if (!stored) return ""
  try {
    const url = new URL(stored)
    if (payment.trackId) url.searchParams.set("trackId", String(payment.trackId))
    return url.toString()
  } catch (_) {
    return stored
  }
}

// Where the browser goes when there is nothing to hand it to: this service's
// own result page, an absolute URL so it is not resolved against whatever host
// the request happened to arrive on.
const DEFAULT_RESULT_URL = `${DOMAIN}/result`

function redirectResult(res, payment, finalStatus) {
  const stored = (payment && (payment.callbackUrl || "").trim()) || ""
  // A buyer is only ever handed to a callback under catroom.ir. Callers
  // hosted elsewhere (e.g. the bot panel) settle server-to-server via the
  // notify hook — their domain must never appear in the buyer's browser.
  if (stored && isCatroomHost(stored)) {
    const params = new URLSearchParams({
      trackId: payment.trackId || "",
      success: finalStatus === "verified" ? "1" : "0",
      status: finalStatus,
      orderId: payment.orderId || ""
    })
    const sep = stored.includes("?") ? "&" : "?"
    return res.redirect(stored + sep + params.toString())
  }
  if (payment && payment.paymentId) {
    return res.redirect(`${DOMAIN}/checkout/result/${payment.paymentId}`)
  }
  return res.redirect(`${DEFAULT_RESULT_URL}?status=${finalStatus}`)
}

// --------------------------------
// ساخت نشست زیبال (استفاده مشترک)
// --------------------------------

// Asks Zibal for a new session and records it. One helper for the page route
// and the JSON API so both keep the expiry clock in step.
async function createSession(payment) {
  const result = await zibal.request({
    amount: payment.amount,
    callbackUrl: bankCallbackUrl({ ...payment, trackId: undefined }),
    orderId: payment.orderId
  })

  if (result.result !== 100) {
    return { ok: false, result }
  }

  const trackId = String(result.trackId).replace(".0", "")

  // Re-point the CALLER's callback at this session's trackId: an order gets a
  // new one every time its session ages out, and the callback must carry the
  // live id. The bank callback is never stored here — it would overwrite the
  // caller's URL and strand the buyer on this service's own page.
  const withTrack = { ...payment, trackId }
  db.prepare(`
UPDATE payments SET trackId=?,status='pending',trackedAt=?,callbackUrl=?
WHERE paymentId=?
`).run(trackId, Date.now(), callerCallbackUrl(withTrack), payment.paymentId)

  return { ok: true, trackId }
}

// --------------------------------
// شروع پرداخت
// --------------------------------

app.get("/pay/:paymentId", async (req, res) => {

  const paymentId = req.params.paymentId

  const payment = paymentByPaymentID(paymentId)

  if (!payment) {
    return res.status(404).type("html").send(expiredPage("این لینک پرداخت پیدا نشد."))
  }

  if (payment.status === "verified") {
    return res.send("پرداخت قبلا انجام شده")
  }

  // Every /pay response carries the session cookie — including the
  // fresh-session shortcut below. It used to be set only when a NEW Zibal
  // session was created, so a second open of the pay link (or a link preview
  // that created the session first) sent the buyer to the bank with no
  // cookie, and their return got «این لینک قابل استفاده نیست» even though
  // they were the paying browser.
  setPayCookie(res, paymentId)

  // A session that is still fresh is reused: creating a second Zibal session
  // for the same order risks two payable links for one purchase.
  if (isSessionFresh(payment)) {
    return res.redirect(`https://gateway.zibal.ir/start/${payment.trackId}`)
  }

  try {

    const session = await createSession(payment)

    if (!session.ok) {
      console.log(session.result)
      return res.redirect(`${DOMAIN}/result?status=failed`)
    }

    // ریدایرکت به زیبال
    res.redirect(`https://gateway.zibal.ir/start/${session.trackId}`)

  } catch (err) {

    console.log(err)
    res.send("error connecting to zibal")

  }

})

function cookieHash(paymentId) {
  return crypto.createHash("sha256")
    .update(paymentId + (process.env.COOKIE_SECRET || "mysupersecret"))
    .digest("hex")
}

// One cookie PER PAYMENT (the id is in the name), so opening another pay
// link never overwrites the session of one already in flight — the old
// single-slot cookie made every earlier return fail as «payment not valid».
// Lifetime is generous (3h): it must outlive the buyer's detour through the
// bank page, and the cookie only ever gates DISPLAY, never settlement.
function payCookieName(paymentId) {
  return "payment_auth_" + paymentId
}

function setPayCookie(res, paymentId) {
  res.setHeader(
    "Set-Cookie",
    `${payCookieName(paymentId)}=${cookieHash(paymentId)}; HttpOnly; SameSite=Lax; Path=/; Max-Age=10800`
  )
}

// Does this browser hold the session that /pay opened for THIS payment? The
// legacy single-slot name is still honored for sessions started before the
// per-payment cookie existed.
function paySessionOK(req, paymentId) {
  const raw = req.headers.cookie
  if (!raw) return false
  const jar = {}
  raw.split(";").forEach(c => {
    const [key, value] = c.split("=").map(v => v.trim())
    jar[key] = value
  })
  const hash = cookieHash(paymentId)
  return jar[payCookieName(paymentId)] === hash || jar["payment_auth"] === hash
}

// What a stranger gets: one fixed page that reveals nothing — no ids, no
// amount, no status, and above all no callbackUrl («where the link goes»).
function deniedPage() {
  return expiredPage("این لینک در این مرورگر باز نشده است یا جلسهٔ آن منقضی شده است.")
}

// --------------------------------
// callback
// --------------------------------

// The bank sends the buyer's browser back here (Zibal appends its verdict as
// query params). Registered at the pretty /checkout/return/:orderId path —
// the buyer's address bar reads like a page, not a raw handler — and at the
// bare /callback kept for rows that stored that address before this change.
async function handleBankReturn(req, res) {

  const { trackId, success, status, orderId } = req.query

  if (!trackId && !orderId) {
    return res.send("invalid callback")
  }

  let payment = null

  if (trackId) {
    payment = db.prepare(`
      SELECT * FROM payments WHERE trackId=?
    `).get(String(trackId))
  }

  if (!payment && orderId) {
    payment = paymentByOrderID(orderId)
  }

  // Nothing to redirect to: the row is gone or the ids do not match, so there
  // is no stored callbackUrl to send the buyer back with. Say so plainly
  // instead of the bare "payment not found" a buyer cannot act on.
  if (!payment) {
    console.log("payment not found", trackId, orderId)
    res.status(404)
    return res.send("این پرداخت پیدا نشد. لطفاً از داخل برنامه خرید را دوباره باز کنید.")
  }

  // --------------------------
  // تسویه (بدون دیوار کوکی)
  // --------------------------

  // The return URL itself (orderId + trackId) is the capability, and every
  // settle step is corroborated with Zibal. The old cookie wall is gone: it
  // answered «payment not valid» to real buyers (the cookie dies after 15
  // minutes and is overwritten by any other /pay visit) and skipped both
  // settlement and the caller's hook — so the bot never announced the result.

  let finalStatus = "failed"

  try {

    // The bank's success flag is a hint, not the verdict — verify decides.
    // Zibal answers 100 for a fresh settle and 201 for "already verified";
    // both mean the money is in.
    const verified = await verifyOnce(payment, trackId)

    if (verified.ok) {

      finalStatus = "verified"
      markVerified(payment.paymentId, trackId || payment.trackId, verified.refId)

    } else if (isDefinitelyUnpaid(verified.result)) {

      console.log("verify: unpaid", verified.result && verified.result.result)
      markFailedPayment(payment.paymentId)

    } else {

      // Zibal could not answer — leave the row pending for the caller's
      // sweeper / «بررسی پرداخت» rather than failing a payment that may be paid.
      console.log("verify: unknown", verified.result)
      finalStatus = "pending"

    }

  } catch (err) {

    console.log("verify error", err)
    finalStatus = "pending"

  }

  // --------------------------
  // redirect to user callback
  // --------------------------

  // The verified/failed status is what the caller reads, so it is sent as the
  // outcome rather than echoing the bank's raw flags back.
  // A verified buyer is handed back only to a catroom.ir caller; every other
  // buyer — and every non-verified outcome — lands on the pretty result page
  // at a clean address instead of dumping query-string noise into the address
  // bar. The app is notified over the hook either way.
  // The response is only for the browser that started this payment: the
  // result page shows the amount, the ids and where the buyer is sent next,
  // so a stranger holding the URL must not see any of it. Settlement above
  // runs for everyone (it is Zibal-corroborated and only tells the caller
  // app), so the bot still announces the result even when the buyer's
  // cookie is gone.
  if (!paySessionOK(req, payment.paymentId)) {
    return res.status(403).type("html").send(deniedPage())
  }

  if (finalStatus === "verified") {
    return redirectResult(res, payment, finalStatus)
  }
  return res.redirect(`${DOMAIN}/checkout/result/${payment.paymentId}`)
}

app.get("/callback", handleBankReturn)
app.get("/checkout/return/:orderId", handleBankReturn)

// Pretty result page at a clean address (no query-string noise): reads the
// row and renders the verdict, then hands the buyer back to the app that
// created the payment («ساخت پرداخت»'s stored callbackUrl).
app.get("/checkout/result/:paymentId", (req, res) => {
  const payment = paymentByPaymentID(req.params.paymentId)
  if (!payment) {
    return res.status(404).type("html").send(expiredPage("این لینک پرداخت پیدا نشد."))
  }
  // Same wall as the return handler: this page names the amount, the ids
  // and the buyer's next hop — only the paying browser may see it.
  if (!paySessionOK(req, payment.paymentId)) {
    return res.status(403).type("html").send(deniedPage())
  }
  const ok = payment.status === "verified"
  const pending = payment.status === "pending" || payment.status === "created"
  const message = ok
    ? "پرداخت شما با موفقیت انجام شد و خرید در حال تکمیل است."
    : pending
      ? "پرداخت شما در حال بررسی است. اگر مبلغی از حساب شما کسر شده باشد، تا چند دقیقه دیگر خریدتان شارژ می‌شود؛ نیازی به پرداخت دوباره نیست."
      : "پرداخت انجام نشد یا انصراف دادید. اگر مبلغی از حساب شما کسر شده باشد، بانک آن را بازمی‌گرداند."
  res.type("html").send(resultPage({
    success: ok,
    message,
    trackId: payment.trackId || "",
    orderId: payment.orderId || "",
    amount: payment.amount
  }))
})

// verifyOnce settles one Zibal session and reports whether the money arrived.
// A row already marked verified answers from the stored result without calling
// Zibal again (its trackId may have been purged by then).
async function verifyOnce(payment, trackId) {
  if (payment.status === "verified") {
    return { ok: true, refId: payment.verifyRefId || "", cached: true }
  }
  const id = String(trackId || payment.trackId || "")
  if (!id) return { ok: false, result: "missing trackId" }
  let verify
  try {
    verify = await zibal.verify({ trackId: id })
  } catch (err) {
    // The zibal package rejects with the payload for anything but 100, so a
    // 201 "already verified" arrives here — and it means the money is in.
    // Treating it as a failure is what left paid orders marked failed.
    if (err && (err.result === 201 || err.result === 100)) {
      return { ok: true, refId: String(err.refNumber || payment.verifyRefId || "") }
    }
    return { ok: false, result: err }
  }
  if (verify.result === 100 || verify.result === 201) {
    return { ok: true, refId: String(verify.refNumber || payment.verifyRefId || "") }
  }
  return { ok: false, result: verify }
}

// A Zibal verify answer that is a real code other than 100/201 (202 "not
// done", 203 "bad trackId", ...) means no money moved. Anything without a
// numeric code is an unknown — a network say-so must never fail a payment.
function isDefinitelyUnpaid(result) {
  return !!(result && typeof result.result === "number" && result.result !== 100 && result.result !== 201)
}

// --------------------------------
// نتیجه پرداخت
// --------------------------------

// The landing page for payments that have no callbackUrl to hand the buyer
// back to. It used to be commented out, so every redirect here answered 404 —
// the buyer saw a broken page and their app never learned the outcome.
app.get("/result", (req, res) => {

  const status = req.query.status
  const verified = status === "verified" || status === "success"
  const pending = status === "pending"

  res.status(200).type("html").send(`<!doctype html>
<html lang="fa" dir="rtl"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>نتیجه پرداخت</title>
<style>
body{font:16px/1.9 system-ui,sans-serif;background:#f4f6f9;color:#17212b;margin:0;padding:24px}
.card{max-width:520px;margin:9vh auto;background:#fff;border-radius:16px;padding:28px;box-shadow:0 8px 32px #0002}
h1{margin:0 0 12px;font-size:20px}p{margin:0;color:#53606d}
.ok h1{color:#18864b}.err h1{color:#b42318}
</style></head><body><main class="card ${verified ? "ok" : "err"}">
<h1>${verified ? "پرداخت تأیید شد" : pending ? "در حال بررسی پرداخت" : "پرداخت انجام نشد"}</h1>
<p>${verified
    ? "مبلغ پرداخت شد. حالا به برنامه برگردید تا خرید تکمیل شود."
    : pending
      ? "پرداخت شما در حال بررسی است. اگر مبلغ از حساب شما کسر شده باشد، تا چند دقیقه دیگر خرید در برنامه شارژ می‌شود؛ نیازی به پرداخت دوباره نیست."
      : "پرداخت انجام نشد یا انصراف دادید. اگر مبلغی از حساب شما کسر شده باشد، بانک آن را بازمی‌گرداند. برای تلاش دوباره از داخل برنامه اقدام کنید."}</p>
</main></body></html>`)

})

// The one page shown for a link that can no longer be used. It names the
// reason and the single action that works: start the purchase again from the
// app. Reuse the result page's card so the buyer sees one visual language.
function expiredPage(message) {
  return `<!doctype html>
<html lang="fa" dir="rtl"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>لینک پرداخت</title>
<style>
body{font:16px/1.9 system-ui,sans-serif;background:#f4f6f9;color:#17212b;margin:0;padding:24px}
.card{max-width:520px;margin:9vh auto;background:#fff;border-radius:16px;padding:28px;box-shadow:0 8px 32px #0002}
h1{margin:0 0 12px;font-size:20px;color:#b42318}p{margin:0;color:#53606d}
</style></head><body><main class="card err">
<h1>این لینک قابل استفاده نیست</h1>
<p>${message} برای پرداخت، خرید را از داخل برنامه دوباره باز کنید؛ هر بار یک لینک تازه ساخته می‌شود.</p>
</main></body></html>`
}

//database list

// Operator debug view of every payments row (callbackUrl/notifyUrl included)
// — it must never be public. Fail closed: without DB_VIEW_KEY configured the
// route does not exist at all, and with it the key must come as ?key=...
const DB_VIEW_KEY = process.env.DB_VIEW_KEY || ""

app.get("/db", (req, res) => {
  if (!DB_VIEW_KEY || req.query.key !== DB_VIEW_KEY) {
    return res.status(404).send("not found")
  }

  const table = req.query.table
  const page = parseInt(req.query.page || 1)
  const limit = 20
  const offset = (page - 1) * limit

  const style = `
<style>
body{
  font-family: sans-serif;
  background:#f4f6f9;
  margin:0;
  padding:30px;
}
.container{
  max-width:1100px;
  margin:auto;
  background:#fff;
  padding:25px;
  border-radius:10px;
  box-shadow:0 2px 10px rgba(0,0,0,0.08);
}
h2{
  margin-top:0;
  color:#333;
}
table{
  width:100%;
  border-collapse:collapse;
  margin-top:15px;
  font-size:14px;
}
th{
  background:#0078d7;
  color:#fff;
  padding:10px;
  text-align:left;
}
td{
  padding:8px 10px;
  border-bottom:1px solid #e6e6e6;
}
tr:hover{
  background:#f2f7ff;
}
a{
  color:#0078d7;
  text-decoration:none;
}
a:hover{
  text-decoration:underline;
}
.tables a{
  display:block;
  padding:8px 10px;
  border:1px solid #ddd;
  margin:5px 0;
  border-radius:6px;
  background:#fafafa;
}
.tables a:hover{
  background:#eef4ff;
}
.pagination{
  margin-top:20px;
}
.pagination a{
  display:inline-block;
  padding:6px 10px;
  border:1px solid #ddd;
  border-radius:5px;
  margin:3px;
  background:#fafafa;
}
.pagination a:hover{
  background:#0078d7;
  color:white;
  border-color:#0078d7;
}
.back{
  margin-top:20px;
  display:inline-block;
}
</style>
`

  // -------------------------
  // نمایش لیست جدول‌ها
  // -------------------------

  if (!table) {

    const tables = db.prepare(`
SELECT name FROM sqlite_master
WHERE type='table'
`).all()

    let html = `
<html>
<head>
<meta charset="UTF-8">
<title>Database Tables</title>
${style}
</head>
<body>
<div class="container">
<h2>Database Tables</h2>
<div class="tables">
`

    tables.forEach(t => {
      html += `<a href="/payment/db?table=${t.name}">${t.name}</a>`
    })

    html += `
</div>
</div>
</body>
</html>
`

    return res.send(html)
  }

  try {

    // Table names are interpolated into SQL, so only a known table may pass.
    const known = db.prepare(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`).get(String(table))
    if (!known) return res.status(400).send("unknown table")

    const rows = db.prepare(`
SELECT * FROM "${known.name}"
LIMIT ? OFFSET ?
`).all(limit, offset)

    const count = db.prepare(`
SELECT COUNT(*) as c FROM "${known.name}"
`).get().c

    const pages = Math.ceil(count / limit)

    let html = `
<html>
<head>
<meta charset="UTF-8">
<title>${known.name}</title>
${style}
</head>
<body>
<div class="container">

<h2>Table: ${known.name}</h2>

<table>
<tr>
`

    if (rows.length > 0) {

      Object.keys(rows[0]).forEach(col => {
        html += `<th>${col}</th>`
      })

      html += "</tr>"

      rows.forEach(row => {

        html += "<tr>"

        Object.values(row).forEach(v => {
          html += `<td>${v}</td>`
        })

        html += "</tr>"

      })

    }

    html += "</table>"

    html += `<div class="pagination">`

    for (let i = 1; i <= pages; i++) {

      html += `<a href="/payment/db?table=${known.name}&page=${i}">${i}</a>`

    }

    html += `</div>`

    html += `<a class="back" href="/payment/db">← بازگشت به جدول‌ها</a>`

    html += `
</div>
</body>
</html>
`

    res.send(html)

  } catch (err) {

    res.send("error loading table")

  }

})

// api routes

app.post("/api/create-payment", (req, res) => {

  const { orderId, amount, callbackUrl, notifyUrl } = req.body

  if (!orderId || !amount) {

    return res.status(400).json({
      success: false,
      message: "orderId and amount required"
    })
  }

  // One order id, one payment. A replayed create (the app re-opening the same
  // checkout after a restart) must hand back the same link, never a second
  // payable one.
  const existing = paymentByOrderID(String(orderId))
  if (existing && existing.status !== "failed") {
    return res.json({
      success: true,
      paymentId: existing.paymentId,
      paymentLink: `${DOMAIN}/pay/${existing.paymentId}`
    })
  }

  const paymentId = crypto.randomBytes(8).toString("hex")

  db.prepare(`
  INSERT INTO payments(paymentId,orderId,amount,status,callbackUrl,notifyUrl)
  VALUES(?,?,?,?,?,?)
  `).run(
    paymentId,
    orderId,
    amount,
    "created",
    callbackUrl || "",
    notifyUrl || ""
  )

  const paymentLink = `${DOMAIN}/pay/${paymentId}`

  res.json({
    success: true,
    paymentId,
    paymentLink
  })


})

app.get("/api/start/:paymentId", async (req, res) => {

  const paymentId = req.params.paymentId

  const payment = paymentByPaymentID(paymentId)

  if (!payment) {
    return res.status(404).json({
      success: false,
      message: "payment not found"
    })
  }

  if (isSessionFresh(payment)) {
    return res.json({
      success: true,
      trackId: payment.trackId,
      paymentUrl: `https://gateway.zibal.ir/start/${payment.trackId}`
    })
  }

  try {

    const session = await createSession(payment)

    if (!session.ok) {
      return res.json({
        success: false,
        message: "zibal error",
        data: session.result
      })
    }

    res.json({
      success: true,
      trackId: session.trackId,
      paymentUrl: `https://gateway.zibal.ir/start/${session.trackId}`
    })

  } catch (err) {

    res.status(500).json({
      success: false,
      message: "connection error"
    })

  }

})

app.get("/api/status/:orderId", (req, res) => {

  const payment = paymentByOrderID(req.params.orderId)

  if (!payment) {

    return res.json({ status: "not_found" })

  }

  res.json(payment)

})


app.get("/api/verify/:orderId", async (req, res) => {

  const payment = paymentByOrderID(req.params.orderId)

  if (!payment) {

    // A checkout that was never started here is a plain "not found"; the
    // caller's own order id is the only thing it knows.
    return res.json({ status: "not_found" })

  }

  // Already settled: answer from the row. Zibal purges old sessions, so asking
  // it again would answer "transaction failed" for a purchase that succeeded.
  if (payment.status === "verified") {
    return res.json({
      payment,
      verify: { result: 100, success: true, cached: true }
    })
  }

  let verify
  try {
    verify = await verifyOnce(payment, payment.trackId)
  } catch (e) {
    verify = { ok: false, result: e }
  }

  if (verify.ok) {
    markVerified(payment.paymentId, payment.trackId, verify.refId)
    const fresh = paymentByPaymentID(payment.paymentId)
    return res.json({
      payment: fresh,
      verify: { result: 100, success: true, refNumber: verify.refId }
    })
  }

  res.json({
    payment: payment,
    verify: verify.result
  })

})



app.get("/quick-pay", async (req, res) => {
  const { amount: encodedAmount, callbackUrl } = req.query

  let amount
  try {
    amount = parseInt(Buffer.from(encodedAmount, "base64").toString("utf8"))
    if (isNaN(amount) || amount <= 0) throw new Error()
  } catch {
    return res.status(400).json({ error: "مبلغ نامعتبر است" })
  }

  const orderId = "QP-" + Date.now() + "-" + crypto.randomBytes(3).toString("hex")
  const paymentId = crypto.randomBytes(8).toString("hex")

  db.prepare(`
    INSERT INTO payments(paymentId, orderId, amount, status, callbackUrl)
    VALUES(?, ?, ?, 'created', ?)
  `).run(paymentId, orderId, parseInt(amount), callbackUrl || "")

  try {
    const payment = paymentByPaymentID(paymentId)
    const session = await createSession(payment)

    if (!session.ok) {
      return res.send("خطا در اتصال به زیبال")
    }

    setPayCookie(res, paymentId)
    res.redirect(`https://gateway.zibal.ir/start/${session.trackId}`)

  } catch (err) {
    console.error(err)
    res.send("خطا در اتصال")
  }
})

function resultPage({ success, message, trackId, orderId, amount }) {
  const color = success ? "#22c55e" : "#ef4444"
  const icon = success ? "✓" : "✕"
  const title = success ? "پرداخت موفق" : "پرداخت ناموفق"

  // The gateway charges ریال; the buyer thinks in تومان. Show whole tomans.
  const toman = amount ? Math.floor(Number(amount) / 10) : 0

  return `<!DOCTYPE html>
<html dir="rtl" lang="fa">
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <title>${title}</title>
  <style>
    * { box-sizing: border-box; margin: 0; padding: 0; }
    body {
      font-family: Tahoma, sans-serif;
      background: #0f172a;
      color: #e2e8f0;
      min-height: 100vh;
      display: flex;
      align-items: center;
      justify-content: center;
    }
    .card {
      background: #1e293b;
      border-radius: 16px;
      padding: 40px 32px;
      width: 100%;
      max-width: 420px;
      text-align: center;
      border: 1px solid #334155;
    }
    .icon {
      width: 72px;
      height: 72px;
      border-radius: 50%;
      background: ${color}22;
      border: 2px solid ${color};
      color: ${color};
      font-size: 32px;
      display: flex;
      align-items: center;
      justify-content: center;
      margin: 0 auto 24px;
    }
    h1 {
      font-size: 22px;
      color: ${color};
      margin-bottom: 8px;
    }
    p.msg {
      color: #94a3b8;
      font-size: 14px;
      margin-bottom: 28px;
    }
    .details {
      background: #0f172a;
      border-radius: 10px;
      padding: 16px;
      text-align: right;
      font-size: 13px;
    }
    .row {
      display: flex;
      justify-content: space-between;
      padding: 6px 0;
      border-bottom: 1px solid #1e293b;
      color: #94a3b8;
    }
    .row:last-child { border-bottom: none; }
    .row span:last-child { color: #e2e8f0; font-family: monospace; }
  </style>
</head>
<body>
  <div class="card">
    <div class="icon">${icon}</div>
    <h1>${title}</h1>
    <p class="msg">${message}</p>
    <div class="details">
      ${amount ? `<div class="row"><span>مبلغ</span><span>${toman.toLocaleString("fa-IR")} تومان</span></div>` : ""}
      ${trackId ? `<div class="row"><span>کد پیگیری</span><span>${trackId}</span></div>` : ""}
      ${orderId ? `<div class="row"><span>شماره سفارش</span><span>${orderId}</span></div>` : ""}
    </div>
  </div>
</body>
</html>`
}


// Quick Pay Callback
app.get("/quick-pay/callback", async (req, res) => {
  const { trackId, success, orderId } = req.query

  const payment = paymentByOrderID(orderId)

  if (!payment) {
    return res.status(404).type("html").send(expiredPage("این لینک پرداخت پیدا نشد."))
  }

  // Same shape as the main return handler: settle first from Zibal's verdict
  // (the bank's flag is a hint), then answer behind the session wall.
  let finalStatus = "failed"
  try {
    const verified = await verifyOnce(payment, trackId)

    if (verified.ok) {
      finalStatus = "verified"
      markVerified(payment.paymentId, trackId, verified.refId)
    } else if (isDefinitelyUnpaid(verified.result)) {
      markFailedPayment(payment.paymentId)
    } else {
      // inconclusive — leave the row for the caller's sweeper
      finalStatus = "pending"
    }
  } catch (err) {
    console.error(err)
    finalStatus = "pending"
  }

  if (!paySessionOK(req, payment.paymentId)) {
    return res.status(403).type("html").send(deniedPage())
  }

  // Same rule as redirectResult: a buyer is only handed to a catroom.ir
  // callback — any other caller's domain stays out of the buyer's browser.
  if (payment.callbackUrl && isCatroomHost(payment.callbackUrl)) {
    return res.redirect(`${payment.callbackUrl}?trackId=${trackId}&success=${finalStatus === "verified" ? "1" : "0"}&status=${finalStatus}&orderId=${orderId}`)
  }
  const ok = finalStatus === "verified"
  return res.send(resultPage({
    success: ok,
    message: ok
      ? "پرداخت با موفقیت انجام شد"
      : finalStatus === "pending"
        ? "پرداخت شما در حال بررسی است. اگر مبلغی کسر شده باشد تا چند دقیقه دیگر خرید شارژ می‌شود."
        : "پرداخت لغو شد یا ناموفق بود",
    trackId, orderId, amount: payment.amount
  }))
})




// --------------------------------

app.listen(port, () => {

  console.log("Gateway running on port", port)

})
