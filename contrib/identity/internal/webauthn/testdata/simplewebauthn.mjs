// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Makes simplewebauthn.json, the interop fixture of the passkeys: it runs SimpleWebAuthn 13.3's browser calls (startRegistration,
// startAuthentication) on options shaped as the module answers them (beginPasskey, passkeyOptions), with navigator.credentials played by a
// software authenticator (node:crypto, ES256), and prints what the calls return. Not run by the gate (it needs node and the package):
//   node simplewebauthn.mjs file:///path/to/@simplewebauthn/browser/esm/index.js > simplewebauthn.json
import { webcrypto, createSign, generateKeyPairSync, createHash } from 'node:crypto';
const swa = await import(process.argv[2]);

const rp = 'localhost', origin = 'http://localhost';
const b64 = (b) => Buffer.from(b).toString('base64url');
const unb64 = (s) => new Uint8Array(Buffer.from(s, 'base64url'));

// the options, as beginPasskey and passkeyOptions answer them (member for member)
const creation = {
  rp: { id: rp, name: rp },
  user: { id: b64(Buffer.from('8f4c4a4e6c0a4d389a8e2b7e4e0a1c01', 'hex')), name: 'ann@example.com', displayName: 'ann@example.com' },
  challenge: b64(webcrypto.getRandomValues(new Uint8Array(32))),
  pubKeyCredParams: [{ type: 'public-key', alg: -7 }, { type: 'public-key', alg: -8 }, { type: 'public-key', alg: -257 }],
  timeout: 300000,
  excludeCredentials: [],
  authenticatorSelection: { residentKey: 'required', requireResidentKey: true, userVerification: 'required' },
  attestation: 'none',
  extensions: { credProps: true },
};
const request = { challenge: b64(webcrypto.getRandomValues(new Uint8Array(32))), rpId: rp, timeout: 300000, userVerification: 'required', allowCredentials: [] };

// CBOR of what an authenticator writes: maps with int or text keys, byte strings, text, small ints
function cbor(v) {
  const head = (major, n) => {
    if (n < 24) return Buffer.from([(major << 5) | n]);
    if (n < 256) return Buffer.from([(major << 5) | 24, n]);
    const b = Buffer.alloc(3); b[0] = (major << 5) | 25; b.writeUInt16BE(n, 1); return b;
  };
  if (typeof v === 'number') return v >= 0 ? head(0, v) : head(1, -1 - v);
  if (typeof v === 'string') return Buffer.concat([head(3, Buffer.byteLength(v)), Buffer.from(v)]);
  if (v instanceof Uint8Array) return Buffer.concat([head(2, v.length), Buffer.from(v)]);
  if (v instanceof Map) {
    const parts = [head(5, v.size)];
    for (const [k, x] of v) parts.push(cbor(k), cbor(x));
    return Buffer.concat(parts);
  }
  throw new Error('cbor');
}

const { privateKey, publicKey: pub } = generateKeyPairSync('ec', { namedCurve: 'P-256' });
const jwk = pub.export({ format: 'jwk' });
const credId = webcrypto.getRandomValues(new Uint8Array(32));
const cose = cbor(new Map([[1, 2], [3, -7], [-1, 1], [-2, unb64(jwk.x)], [-3, unb64(jwk.y)]]));
const rpHash = createHash('sha256').update(rp).digest();
const authData = (flags, count, attested) => {
  const c = Buffer.alloc(4); c.writeUInt32BE(count);
  const parts = [rpHash, Buffer.from([flags]), c];
  if (attested) { const l = Buffer.alloc(2); l.writeUInt16BE(credId.length); parts.push(Buffer.alloc(16), l, Buffer.from(credId), cose); }
  return Buffer.concat(parts);
};
const ab = (b) => new Uint8Array(b).buffer;
const seen = {};

globalThis.PublicKeyCredential = function () {};
globalThis.window = globalThis;
Object.defineProperty(globalThis, 'navigator', { value: { credentials: {
  async create({ publicKey }) {
    seen.create = { challenge: b64(new Uint8Array(publicKey.challenge)), userId: b64(new Uint8Array(publicKey.user.id)), rpId: publicKey.rp.id,
      uv: publicKey.authenticatorSelection.userVerification, algs: publicKey.pubKeyCredParams.map((p) => p.alg) };
    const clientDataJSON = Buffer.from(JSON.stringify({ type: 'webauthn.create', challenge: b64(new Uint8Array(publicKey.challenge)), origin, crossOrigin: false }));
    const ad = authData(0x01 | 0x04 | 0x08 | 0x10 | 0x40, 0, true);
    const attestationObject = cbor(new Map([['fmt', 'none'], ['attStmt', new Map()], ['authData', ad]]));
    return { id: b64(credId), rawId: ab(credId), type: 'public-key', authenticatorAttachment: 'platform',
      response: { clientDataJSON: ab(clientDataJSON), attestationObject: ab(attestationObject), getTransports: () => ['internal', 'hybrid'],
        getPublicKeyAlgorithm: () => -7, getPublicKey: () => ab(pub.export({ format: 'der', type: 'spki' })), getAuthenticatorData: () => ab(ad) },
      getClientExtensionResults: () => ({ credProps: { rk: true } }) };
  },
  async get({ publicKey }) {
    seen.get = { challenge: b64(new Uint8Array(publicKey.challenge)), rpId: publicKey.rpId, uv: publicKey.userVerification, allow: publicKey.allowCredentials ?? null };
    const clientDataJSON = Buffer.from(JSON.stringify({ type: 'webauthn.get', challenge: b64(new Uint8Array(publicKey.challenge)), origin, crossOrigin: false }));
    const ad = authData(0x01 | 0x04 | 0x08 | 0x10, 1, false);
    const sig = createSign('SHA256').update(Buffer.concat([ad, createHash('sha256').update(clientDataJSON).digest()])).sign(privateKey);
    return { id: b64(credId), rawId: ab(credId), type: 'public-key', authenticatorAttachment: 'platform',
      response: { clientDataJSON: ab(clientDataJSON), authenticatorData: ab(ad), signature: ab(sig), userHandle: ab(unb64(creation.user.id)) },
      getClientExtensionResults: () => ({}) };
  },
} } });

const registration = await swa.startRegistration({ optionsJSON: creation });
const authentication = await swa.startAuthentication({ optionsJSON: request });
// SimpleWebAuthn decoded the challenges and the user id to the bytes the authenticator signs over, and passed no allowCredentials
if (seen.create.challenge !== creation.challenge || seen.create.userId !== creation.user.id || seen.get.challenge !== request.challenge || seen.get.allow !== null) {
  throw new Error('SimpleWebAuthn did not pass the options through: ' + JSON.stringify(seen));
}
console.log(JSON.stringify({ origin, rp, creation, request, registration, authentication, seen }));
