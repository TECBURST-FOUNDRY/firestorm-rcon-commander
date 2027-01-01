// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// The browser side of passkeys: the server sends WebAuthn options as JSON (binary values as base64url), the browser
// API wants buffers, and the answer goes back as JSON again.

import { isMock } from '../api'
import { confirm } from '../components/confirm'
import { t } from '../i18n'

export const webauthnSupported = () =>
  isMock || (typeof window !== 'undefined' && !!window.PublicKeyCredential && !!navigator.credentials)

/** Mock mode has no authenticator: a dialog stands in for the browser's passkey prompt. */
async function simulatedPrompt(): Promise<unknown> {
  if (
    !(await confirm({
      title: t('passkey.simulateTitle'),
      body: t('passkey.simulateBody'),
      confirmLabel: t('passkey.simulateApprove'),
    }))
  )
    throw new DOMException('cancelled', 'NotAllowedError')
  return { simulated: true }
}

const b64uToBuf = (s: string): ArrayBuffer => {
  const pad = '='.repeat((4 - (s.length % 4)) % 4)
  const bin = atob((s + pad).replace(/-/g, '+').replace(/_/g, '/'))
  const out = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out.buffer
}
const bufToB64u = (b: ArrayBuffer | ArrayBufferView | null | undefined): string => {
  if (!b) return ''
  const u = b instanceof ArrayBuffer ? new Uint8Array(b) : new Uint8Array(b.buffer, b.byteOffset, b.byteLength)
  let s = ''
  for (const c of u) s += String.fromCharCode(c)
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}

interface JsonDescriptor {
  id: string
  type: string
  transports?: string[]
}
const desc = (d: JsonDescriptor) => ({ ...d, id: b64uToBuf(d.id) }) as PublicKeyCredentialDescriptor

/** Asks the authenticator to create a passkey; the answer is what POST .../finish takes. */
export async function createPasskey(options: unknown): Promise<unknown> {
  if (isMock) return simulatedPrompt()
  const pk = (options as { publicKey: Record<string, any> }).publicKey
  const cred = (await navigator.credentials.create({
    publicKey: {
      ...pk,
      challenge: b64uToBuf(pk.challenge),
      user: { ...pk.user, id: b64uToBuf(pk.user.id) },
      excludeCredentials: (pk.excludeCredentials ?? []).map(desc),
    } as PublicKeyCredentialCreationOptions,
  })) as PublicKeyCredential | null
  if (!cred) throw new DOMException('cancelled', 'NotAllowedError')
  const r = cred.response as AuthenticatorAttestationResponse
  return {
    id: cred.id,
    rawId: bufToB64u(cred.rawId),
    type: cred.type,
    authenticatorAttachment: cred.authenticatorAttachment ?? undefined,
    clientExtensionResults: cred.getClientExtensionResults(),
    response: {
      clientDataJSON: bufToB64u(r.clientDataJSON),
      attestationObject: bufToB64u(r.attestationObject),
      transports: r.getTransports?.() ?? [],
    },
  }
}

/** Asks the authenticator to prove a passkey (a second factor, or a passwordless sign-in). */
export async function getPasskey(options: unknown): Promise<unknown> {
  if (isMock) return simulatedPrompt()
  const pk = (options as { publicKey: Record<string, any> }).publicKey
  const cred = (await navigator.credentials.get({
    publicKey: {
      ...pk,
      challenge: b64uToBuf(pk.challenge),
      allowCredentials: (pk.allowCredentials ?? []).map(desc),
    } as PublicKeyCredentialRequestOptions,
  })) as PublicKeyCredential | null
  if (!cred) throw new DOMException('cancelled', 'NotAllowedError')
  const r = cred.response as AuthenticatorAssertionResponse
  return {
    id: cred.id,
    rawId: bufToB64u(cred.rawId),
    type: cred.type,
    authenticatorAttachment: cred.authenticatorAttachment ?? undefined,
    clientExtensionResults: cred.getClientExtensionResults(),
    response: {
      clientDataJSON: bufToB64u(r.clientDataJSON),
      authenticatorData: bufToB64u(r.authenticatorData),
      signature: bufToB64u(r.signature),
      userHandle: bufToB64u(r.userHandle),
    },
  }
}
