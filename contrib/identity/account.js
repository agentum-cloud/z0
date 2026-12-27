/* Copyright 2026 Agentum Cloud, LLC
   SPDX-License-Identifier: Apache-2.0 */
/* The script of the pages of the account and of the page of the recovery codes (accountScript, provider.go). Every word a person reads is in pages.html.
   b64 and bin stand before it in the page (bytesScript).
   Only this form of comment: html/template drops the others from the page, and the policy of the page allows the script by the hash of its bytes. */
(function () {
  const at = (id) => document.getElementById(id)
  const keys = window.PublicKeyCredential
  const makes = keys && navigator.credentials

  /* the moments of the page, which the server knows in universal time alone, by the clock of this device */
  for (const time of document.querySelectorAll("time")) {
    time.textContent = new Intl.DateTimeFormat("en-GB", "clock" in time.dataset ? { dateStyle: "long", timeStyle: "short" } : { dateStyle: "long" }).format(new Date(time.dateTime))
  }

  /* a second press sends nothing while the first is on its way */
  let sent = false
  document.addEventListener("submit", (e) => {
    if (e.defaultPrevented) return
    if (sent) e.preventDefault()
    sent = true
    setTimeout(() => { sent = false }, 5000)
  })

  /* the account: the way to a new passkey where the browser makes one, and the passkeys that still sign in, for the password manager to forget the others */
  const add = at("add_passkey")
  if (add && makes) add.hidden = false
  const list = at("passkeys")
  if (list && list.dataset.accepted && keys && keys.signalAllAcceptedCredentials) keys.signalAllAcceptedCredentials(JSON.parse(list.dataset.accepted)).catch(() => {})

  /* the JSON forms of WebAuthn Level 3 (5.1), read and written by hand: what the browser is asked, and what the server is told */
  const asked = (o) => Object.assign({}, o, {
    challenge: bin(o.challenge),
    user: Object.assign({}, o.user, { id: bin(o.user.id) }),
    excludeCredentials: o.excludeCredentials.map((c) => Object.assign({}, c, { id: bin(c.id) })),
  })
  const told = (c) => JSON.stringify({
    id: c.id, rawId: b64(c.rawId), type: c.type,
    response: { clientDataJSON: b64(c.response.clientDataJSON), attestationObject: b64(c.response.attestationObject), transports: c.response.getTransports ? c.response.getTransports() : [] },
  })

  /* a new passkey: the options are asked for when the button is pressed, and a refusal of them is the server's to say, on a page */
  const form = at("new_passkey")
  if (form && makes) {
    let busy = false
    at("no_ceremony").hidden = true
    form.hidden = false
    at("name").focus()
    form.addEventListener("submit", (e) => {
      e.preventDefault()
      if (busy) return
      busy = true
      at("not_made").hidden = at("made_before").hidden = true
      const waiting = at("waiting")
      waiting.textContent = waiting.dataset.said
      fetch(form.dataset.options, { method: "POST", body: new URLSearchParams(new FormData(form)) })
        .then((answer) => answer.ok ? answer.json().then((options) => navigator.credentials.create({ publicKey: asked(options) })) : null)
        .then((made) => {
          at("credential").value = made ? told(made) : ""
          form.submit()
        })
        .catch((fault) => {
          busy = false
          waiting.textContent = ""
          at(fault.name === "InvalidStateError" ? "made_before" : "not_made").hidden = false
        })
    })
  }

  /* the recovery codes: copied one to a line */
  const copy = at("copy_codes")
  if (copy && navigator.clipboard) {
    copy.hidden = false
    copy.addEventListener("click", () => {
      const say = (words) => { at("copied").textContent = words }
      say("")
      navigator.clipboard.writeText(Array.from(document.querySelectorAll("#recovery_codes code"), (code) => code.textContent).join("\n"))
        .then(() => say(copy.dataset.done), () => say(copy.dataset.failed))
    })
  }
})()
