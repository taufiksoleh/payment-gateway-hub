export type Status = 'pending' | 'paid' | 'failed' | 'expired' | 'cancelled' | 'partially_refunded' | 'refunded';
export type Method = 'virtual_account' | 'qris' | 'ewallet' | 'retail_outlet' | 'card';

export interface Customer { name?: string; email?: string; phone?: string }

export interface Action {
  virtual_account_number?: string;
  biller_code?: string;
  qr_string?: string;
  qr_image_url?: string;
  redirect_url?: string;
  deep_link_url?: string;
  payment_code?: string;
}

export interface Payment {
  id: string;
  order_id: string;
  provider: string;
  provider_ref?: string;
  method: Method;
  channel: string;
  amount: number;
  currency: string;
  refunded_amount: number;
  pending_refund_amount?: number;
  provider_attempts?: { provider: string; error: string; at: string }[];
  status: Status;
  failure_reason?: string;
  description?: string;
  customer?: Customer;
  estimated_fee?: number;
  saved_method_id?: string;
  link_id?: string;
  status_url?: string;
  action: Action;
  expires_at?: string;
  paid_at?: string;
  created_at: string;
  updated_at: string;
}

export interface CreatePaymentParams {
  order_id: string;
  /** Omit to let routing choose. */
  provider?: string;
  method: Method;
  channel: string;
  amount: number;
  currency?: string;
  description?: string;
  customer?: Customer;
  expires_at?: string;
  return_url?: string;
  save_payment_method?: boolean;
  customer_ref?: string;
}

export interface PaymentFilter {
  status?: Status; provider?: string; method?: Method; order_id?: string;
  created_from?: string; created_to?: string; limit?: number; cursor?: string;
}

export interface PaymentLink {
  id: string; url: string; status: 'active' | 'completed' | 'expired' | 'deactivated';
  amount?: number; description: string; channels: { method: Method; channel: string }[];
  provider?: string; single_use: boolean; suggest_cheapest: boolean; payments: number;
  expires_at?: string; paid_at?: string; deactivated_at?: string; created_at: string;
}

export interface CreatePaymentLinkParams {
  amount?: number; description: string; channels: { method: Method; channel: string }[];
  provider?: string; single_use?: boolean; expires_at?: string; suggest_cheapest?: boolean;
}

export interface Webhook {
  id: string; type: string; payment_id: string; status: 'pending' | 'delivered' | 'dead';
  attempts: number; last_error?: string; next_attempt_at?: string; created_at: string;
  delivered_at?: string; dead_at?: string; payload?: unknown;
}

export interface Event { id: string; type: string; created_at: string; data: Payment }

export interface RequestOptions { idempotencyKey?: string }

export class HubError extends Error {
  status: number; code: string; field?: string; requestId?: string;
}
export class InvalidSignatureError extends Error {}

export class Hub {
  constructor(baseUrl: string, apiKey: string, options?: { timeoutMs?: number; fetch?: typeof fetch });
  payments: {
    create(params: CreatePaymentParams, opts?: RequestOptions): Promise<Payment>;
    get(id: string): Promise<Payment>;
    list(filter?: PaymentFilter): Promise<{ payments: Payment[]; next_cursor?: string }>;
    refund(id: string, params?: { amount?: number; reason?: string }, opts?: RequestOptions): Promise<Payment>;
    sync(id: string): Promise<Payment>;
    /** Test mode: settle a payment made with the "test" provider. */
    simulate(id: string, status: 'paid' | 'failed' | 'expired' | 'cancelled', failureReason?: string): Promise<Payment>;
    events(id: string): Promise<Webhook[]>;
  };
  paymentLinks: {
    create(params: CreatePaymentLinkParams): Promise<PaymentLink>;
    get(id: string): Promise<PaymentLink>;
    list(filter?: { limit?: number; cursor?: string }): Promise<{ links: PaymentLink[]; next_cursor?: string }>;
    deactivate(id: string): Promise<PaymentLink>;
  };
  webhooks: {
    list(filter?: { status?: 'pending' | 'delivered' | 'dead'; payment_id?: string; limit?: number; cursor?: string }): Promise<{ webhooks: Webhook[]; next_cursor?: string }>;
    get(id: string): Promise<Webhook>;
    replay(id: string): Promise<Webhook>;
  };
  request<T = unknown>(method: string, path: string, body?: unknown, opts?: RequestOptions): Promise<T>;
}

export function verifyWebhook(
  rawBody: string | Buffer, header: string | undefined, secret: string,
  options?: { toleranceSeconds?: number; now?: number },
): Event;

export const SIGNATURE_HEADER: 'x-hub-signature';
