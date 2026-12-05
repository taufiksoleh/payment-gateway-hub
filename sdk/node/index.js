// Node.js client for Payment Gateway Hub. No dependencies: it uses the
// built-in fetch (Node 18+) and node:crypto.
import { createHmac, timingSafeEqual } from 'node:crypto';

export class HubError extends Error {
  constructor(status, code, message, field, requestId) {
    super(`hub: ${status} ${code}: ${message}${field ? ` (${field})` : ''}`);
    this.name = 'HubError';
    this.status = status;
    this.code = code;
    this.field = field;
    this.requestId = requestId;
  }
}

export class InvalidSignatureError extends Error {
  constructor() {
    super('hub: invalid webhook signature');
    this.name = 'InvalidSignatureError';
  }
}

export class Hub {
  /**
   * @param {string} baseUrl e.g. https://pay.example.com
   * @param {string} apiKey your merchant API key
   * @param {{timeoutMs?: number, fetch?: typeof fetch}} [options]
   */
  constructor(baseUrl, apiKey, options = {}) {
    this.baseUrl = baseUrl.replace(/\/+$/, '');
    this.apiKey = apiKey;
    this.timeoutMs = options.timeoutMs ?? 30000;
    this.fetch = options.fetch ?? globalThis.fetch;
    this.payments = {
      create: (params, opts) => this.request('POST', '/v1/payments', params, opts),
      get: (id) => this.request('GET', `/v1/payments/${enc(id)}`),
      list: (filter = {}) => this.request('GET', `/v1/payments${query(filter)}`),
      refund: (id, params = {}, opts) => this.request('POST', `/v1/payments/${enc(id)}/refunds`, params, opts),
      sync: (id) => this.request('POST', `/v1/payments/${enc(id)}/sync`),
      simulate: (id, status, failureReason) =>
        this.request('POST', `/v1/payments/${enc(id)}/simulate`, failureReason ? { status, failure_reason: failureReason } : { status }),
      events: async (id) => (await this.request('GET', `/v1/payments/${enc(id)}/events`)).events,
    };
    this.paymentLinks = {
      create: (params) => this.request('POST', '/v1/payment-links', params),
      get: (id) => this.request('GET', `/v1/payment-links/${enc(id)}`),
      list: (filter = {}) => this.request('GET', `/v1/payment-links${query(filter)}`),
      deactivate: (id) => this.request('POST', `/v1/payment-links/${enc(id)}/deactivate`),
    };
    this.webhooks = {
      list: (filter = {}) => this.request('GET', `/v1/webhooks${query(filter)}`),
      get: (id) => this.request('GET', `/v1/webhooks/${enc(id)}`),
      replay: (id) => this.request('POST', `/v1/webhooks/${enc(id)}/replay`),
    };
  }

  /** Sends a request; opts.idempotencyKey makes creates and refunds safe to retry. */
  async request(method, path, body, opts = {}) {
    const headers = { Authorization: `Bearer ${this.apiKey}`, Accept: 'application/json', 'User-Agent': 'payment-gateway-hub-node' };
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    if (opts.idempotencyKey) headers['Idempotency-Key'] = opts.idempotencyKey;
    const res = await this.fetch(this.baseUrl + path, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: AbortSignal.timeout(this.timeoutMs),
    });
    const text = await res.text();
    const data = text ? JSON.parse(text) : null;
    if (!res.ok) {
      const e = (data && data.error) || {};
      throw new HubError(res.status, e.code ?? 'http_error', e.message ?? res.statusText, e.field, res.headers.get('x-request-id') ?? undefined);
    }
    return data;
  }
}

function enc(id) {
  return encodeURIComponent(id);
}

function query(filter) {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(filter)) {
    if (v !== undefined && v !== null && v !== '') q.set(k, String(v));
  }
  const s = q.toString();
  return s ? `?${s}` : '';
}

/**
 * Verifies the X-Hub-Signature header against the raw body and returns the
 * parsed event. Pass the body exactly as received (a string or Buffer), not
 * re-serialized JSON.
 * @param {string|Buffer} rawBody
 * @param {string|undefined} header
 * @param {string} secret
 * @param {{toleranceSeconds?: number, now?: number}} [options] now is Unix seconds
 */
export function verifyWebhook(rawBody, header, secret, options = {}) {
  const tolerance = options.toleranceSeconds ?? 300;
  const now = options.now ?? Math.floor(Date.now() / 1000);
  let t;
  const sigs = [];
  for (const part of String(header ?? '').split(',')) {
    const i = part.indexOf('=');
    if (i < 0) continue;
    const k = part.slice(0, i).trim();
    const v = part.slice(i + 1).trim();
    if (k === 't') t = v;
    else if (k === 'v1') sigs.push(v);
  }
  if (!t || !/^\d+$/.test(t) || sigs.length === 0) throw new InvalidSignatureError();
  if (Math.abs(now - Number(t)) > tolerance) throw new InvalidSignatureError();
  const body = Buffer.isBuffer(rawBody) ? rawBody : Buffer.from(String(rawBody), 'utf8');
  const want = createHmac('sha256', secret).update(`${t}.`).update(body).digest();
  const ok = sigs.some((s) => {
    if (!/^[0-9a-f]+$/i.test(s) || s.length !== want.length * 2) return false;
    return timingSafeEqual(Buffer.from(s, 'hex'), want);
  });
  if (!ok) throw new InvalidSignatureError();
  return JSON.parse(body.toString('utf8'));
}

export const SIGNATURE_HEADER = 'x-hub-signature';
