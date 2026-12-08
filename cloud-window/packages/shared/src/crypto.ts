import crypto from 'node:crypto';
import type {
  FillCredentials,
  OneTimeFillEnvelope,
  WrappedAmkEnvelope,
} from './protocol.js';

export const PAIRING_WRAP_INFO = Buffer.from('cloud-window/v1/pairing-amk-wrap', 'utf8');
export const ONE_TIME_FILL_INFO = Buffer.from('cloud-window/v1/one-time-password-fill', 'utf8');

// ASN.1 DER prefixes for raw 32-byte X25519 keys (RFC 8410)
const X25519_SPKI_PREFIX = Buffer.from('302a300506032b656e032100', 'hex');
const X25519_PKCS8_PREFIX = Buffer.from('302e020100300506032b656e04220420', 'hex');

export function encodeB64Url(buf: Uint8Array): string {
  return Buffer.from(buf).toString('base64url');
}

export function decodeB64Url(b64: string): Buffer {
  return Buffer.from(b64.trim(), 'base64url');
}

export function generateAmk(): Buffer {
  return crypto.randomBytes(32);
}

export interface RawX25519KeyPair {
  publicKeyRaw: Buffer; // 32 bytes
  privateKeyRaw: Buffer; // 32 bytes
  publicKeyB64: string;
}

export function generateX25519KeyPair(): RawX25519KeyPair {
  const { publicKey, privateKey } = crypto.generateKeyPairSync('x25519');
  const spki = publicKey.export({ type: 'spki', format: 'der' });
  const pkcs8 = privateKey.export({ type: 'pkcs8', format: 'der' });
  const publicKeyRaw = Buffer.from(spki.subarray(-32));
  const privateKeyRaw = Buffer.from(pkcs8.subarray(-32));
  return {
    publicKeyRaw,
    privateKeyRaw,
    publicKeyB64: encodeB64Url(publicKeyRaw),
  };
}

export function x25519DiffieHellman(privateKeyRaw: Buffer, peerPublicKeyRaw: Buffer): Buffer {
  if (privateKeyRaw.length !== 32 || peerPublicKeyRaw.length !== 32) {
    throw new Error('Invalid X25519 raw key length (expected 32 bytes)');
  }
  const privObj = crypto.createPrivateKey({
    key: Buffer.concat([X25519_PKCS8_PREFIX, privateKeyRaw]),
    format: 'der',
    type: 'pkcs8',
  });
  const pubObj = crypto.createPublicKey({
    key: Buffer.concat([X25519_SPKI_PREFIX, peerPublicKeyRaw]),
    format: 'der',
    type: 'spki',
  });
  return crypto.diffieHellman({ privateKey: privObj, publicKey: pubObj });
}

export function hkdfSha256(ikm: Buffer, salt: Buffer, info: Buffer, length = 32): Buffer {
  return Buffer.from(crypto.hkdfSync('sha256', ikm, salt, info, length));
}

/**
 * Seals bytes using AES-256-GCM in Apple CryptoKit / Rust combined wire layout:
 * `nonce (12B) || ciphertext (NB) || authTag (16B)`
 */
export function aesGcmSeal(
  key32: Buffer,
  plaintext: Buffer,
  aad: Buffer,
  explicitNonce12?: Buffer,
): Buffer {
  if (key32.length !== 32) {
    throw new Error('AES-256-GCM key must be 32 bytes');
  }
  const nonce = explicitNonce12 ?? crypto.randomBytes(12);
  if (nonce.length !== 12) {
    throw new Error('AES-256-GCM nonce must be 12 bytes');
  }
  const cipher = crypto.createCipheriv('aes-256-gcm', key32, nonce);
  cipher.setAAD(aad);
  const ct = Buffer.concat([cipher.update(plaintext), cipher.final()]);
  const tag = cipher.getAuthTag();
  return Buffer.concat([nonce, ct, tag]);
}

export function aesGcmOpen(key32: Buffer, combined: Buffer, aad: Buffer): Buffer {
  if (key32.length !== 32) {
    throw new Error('AES-256-GCM key must be 32 bytes');
  }
  if (combined.length < 12 + 16) {
    throw new Error('Invalid AES-256-GCM sealed box length');
  }
  const nonce = combined.subarray(0, 12);
  const tag = combined.subarray(combined.length - 16);
  const ct = combined.subarray(12, combined.length - 16);
  const decipher = crypto.createDecipheriv('aes-256-gcm', key32, nonce);
  decipher.setAAD(aad);
  decipher.setAuthTag(tag);
  return Buffer.concat([decipher.update(ct), decipher.final()]);
}

export function profileAad(accountId: string, version: number): Buffer {
  return Buffer.from(`cloud-window:profile:v1:${accountId}:${version}`, 'utf8');
}

export function sealProfile(
  amk32: Buffer,
  accountId: string,
  version: number,
  plaintextJson: string | Buffer,
): string {
  const pt = Buffer.isBuffer(plaintextJson) ? plaintextJson : Buffer.from(plaintextJson, 'utf8');
  const combined = aesGcmSeal(amk32, pt, profileAad(accountId, version));
  return encodeB64Url(combined);
}

export function openProfile(
  amk32: Buffer,
  accountId: string,
  version: number,
  sealedB64: string,
): Buffer {
  const combined = decodeB64Url(sealedB64);
  return aesGcmOpen(amk32, combined, profileAad(accountId, version));
}

export function wrapAmkForDaemon(
  amk32: Buffer,
  daemonPublicKeyB64: string,
  pairingCode: string,
): WrappedAmkEnvelope {
  const daemonPub = decodeB64Url(daemonPublicKeyB64);
  const eph = generateX25519KeyPair();
  const shared = x25519DiffieHellman(eph.privateKeyRaw, daemonPub);
  const wrapKey = hkdfSha256(
    shared,
    Buffer.from(pairingCode.trim(), 'utf8'),
    PAIRING_WRAP_INFO,
    32,
  );
  const aad = Buffer.concat([daemonPub, eph.publicKeyRaw]);
  const combined = aesGcmSeal(wrapKey, amk32, aad);
  shared.fill(0);
  wrapKey.fill(0);
  eph.privateKeyRaw.fill(0);
  return {
    senderPublicKey: eph.publicKeyB64,
    sealedBox: encodeB64Url(combined),
  };
}

export function unwrapAmkOnDaemon(
  daemonKeyPair: RawX25519KeyPair,
  pairingCode: string,
  envelope: WrappedAmkEnvelope,
): Buffer {
  const senderPub = decodeB64Url(envelope.senderPublicKey);
  const shared = x25519DiffieHellman(daemonKeyPair.privateKeyRaw, senderPub);
  const wrapKey = hkdfSha256(
    shared,
    Buffer.from(pairingCode.trim(), 'utf8'),
    PAIRING_WRAP_INFO,
    32,
  );
  const aad = Buffer.concat([daemonKeyPair.publicKeyRaw, senderPub]);
  const combined = decodeB64Url(envelope.sealedBox);
  const amk = aesGcmOpen(wrapKey, combined, aad);
  shared.fill(0);
  wrapKey.fill(0);
  if (amk.length !== 32) {
    throw new Error('Unwrapped AMK must be 32 bytes');
  }
  return amk;
}

export function sealOneTimeFill(
  targetOtkPublicKeyB64: string,
  browserId: string,
  credentials: FillCredentials,
): OneTimeFillEnvelope {
  const targetPub = decodeB64Url(targetOtkPublicKeyB64);
  const eph = generateX25519KeyPair();
  const shared = x25519DiffieHellman(eph.privateKeyRaw, targetPub);
  const fillKey = hkdfSha256(shared, targetPub, ONE_TIME_FILL_INFO, 32);
  const plaintext = Buffer.from(JSON.stringify(credentials), 'utf8');
  const combined = aesGcmSeal(fillKey, plaintext, Buffer.from(browserId, 'utf8'));
  plaintext.fill(0);
  shared.fill(0);
  fillKey.fill(0);
  eph.privateKeyRaw.fill(0);
  return {
    senderPublicKey: eph.publicKeyB64,
    targetPublicKey: encodeB64Url(targetPub),
    sealedBox: encodeB64Url(combined),
  };
}

export class OneTimeFillSlot {
  private keyPair: RawX25519KeyPair | null;
  private readonly browserId: string;

  constructor(browserId: string) {
    this.browserId = browserId;
    this.keyPair = generateX25519KeyPair();
  }

  public get publicKeyB64(): string {
    if (!this.keyPair) {
      throw new Error('One-time fill key already consumed');
    }
    return this.keyPair.publicKeyB64;
  }

  public consumeAndOpen(envelope: OneTimeFillEnvelope): FillCredentials {
    if (!this.keyPair) {
      throw new Error('One-time fill key already consumed');
    }
    const kp = this.keyPair;
    this.keyPair = null; // Single-use enforcement

    try {
      if (envelope.targetPublicKey !== kp.publicKeyB64) {
        throw new Error('Target one-time public key mismatch');
      }
      const senderPub = decodeB64Url(envelope.senderPublicKey);
      const shared = x25519DiffieHellman(kp.privateKeyRaw, senderPub);
      const fillKey = hkdfSha256(shared, kp.publicKeyRaw, ONE_TIME_FILL_INFO, 32);
      const combined = decodeB64Url(envelope.sealedBox);
      const plaintext = aesGcmOpen(fillKey, combined, Buffer.from(this.browserId, 'utf8'));
      const creds = JSON.parse(plaintext.toString('utf8')) as FillCredentials;
      plaintext.fill(0);
      shared.fill(0);
      fillKey.fill(0);
      return creds;
    } finally {
      kp.privateKeyRaw.fill(0);
    }
  }
}
