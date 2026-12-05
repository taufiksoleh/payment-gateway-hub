<?php

declare(strict_types=1);

namespace PaymentGatewayHub;

/**
 * Client for the hub's API, authenticated with a merchant API key.
 *
 *     $hub = new Client('https://pay.example.com', getenv('HUB_API_KEY'));
 *     $payment = $hub->createPayment([
 *         'order_id' => 'INV-1', 'method' => 'virtual_account', 'channel' => 'bca', 'amount' => 75000,
 *     ], idempotencyKey: 'INV-1');
 */
final class Client
{
    private string $baseUrl;

    /** @var null|callable(string, string, array<string, string>, ?string): array{0: int, 1: string, 2: array<string, string>} */
    private $transport;

    /**
     * @param null|callable $transport replaces curl, for tests: fn(method, url, headers, body) => [status, body, headers]
     */
    public function __construct(string $baseUrl, private string $apiKey, private int $timeoutSeconds = 30, ?callable $transport = null)
    {
        $this->baseUrl = rtrim($baseUrl, '/');
        $this->transport = $transport;
    }

    /** @return array<string, mixed> */
    public function createPayment(array $params, ?string $idempotencyKey = null): array
    {
        return $this->request('POST', '/v1/payments', $params, $idempotencyKey);
    }

    /** @return array<string, mixed> */
    public function getPayment(string $id): array
    {
        return $this->request('GET', '/v1/payments/' . rawurlencode($id));
    }

    /**
     * @param array<string, scalar|null> $filters status, provider, method, order_id, created_from, created_to, limit, cursor
     * @return array{payments: list<array<string, mixed>>, next_cursor?: string}
     */
    public function listPayments(array $filters = []): array
    {
        return $this->request('GET', '/v1/payments' . self::query($filters));
    }

    /** Refunds $amount, or everything refundable when null. */
    public function refundPayment(string $id, ?int $amount = null, ?string $reason = null, ?string $idempotencyKey = null): array
    {
        $body = [];
        if ($amount !== null) {
            $body['amount'] = $amount;
        }
        if ($reason !== null) {
            $body['reason'] = $reason;
        }
        return $this->request('POST', '/v1/payments/' . rawurlencode($id) . '/refunds', (object) $body, $idempotencyKey);
    }

    public function syncPayment(string $id): array
    {
        return $this->request('POST', '/v1/payments/' . rawurlencode($id) . '/sync');
    }

    /** Test mode: settle a payment made with the "test" provider. */
    public function simulatePayment(string $id, string $status, ?string $failureReason = null): array
    {
        $body = ['status' => $status];
        if ($failureReason !== null) {
            $body['failure_reason'] = $failureReason;
        }
        return $this->request('POST', '/v1/payments/' . rawurlencode($id) . '/simulate', $body);
    }

    /** @return list<array<string, mixed>> the webhooks sent for the payment */
    public function paymentEvents(string $id): array
    {
        return $this->request('GET', '/v1/payments/' . rawurlencode($id) . '/events')['events'];
    }

    public function createPaymentLink(array $params): array
    {
        return $this->request('POST', '/v1/payment-links', $params);
    }

    public function getPaymentLink(string $id): array
    {
        return $this->request('GET', '/v1/payment-links/' . rawurlencode($id));
    }

    public function deactivatePaymentLink(string $id): array
    {
        return $this->request('POST', '/v1/payment-links/' . rawurlencode($id) . '/deactivate');
    }

    /** @param array<string, scalar|null> $filters status, payment_id, limit, cursor */
    public function listWebhooks(array $filters = []): array
    {
        return $this->request('GET', '/v1/webhooks' . self::query($filters));
    }

    public function replayWebhook(string $id): array
    {
        return $this->request('POST', '/v1/webhooks/' . rawurlencode($id) . '/replay');
    }

    /**
     * Sends any request. $idempotencyKey makes creates and refunds safe to retry.
     *
     * @return array<string, mixed>
     * @throws HubException
     */
    public function request(string $method, string $path, array|object|null $body = null, ?string $idempotencyKey = null): array
    {
        $headers = [
            'Authorization' => 'Bearer ' . $this->apiKey,
            'Accept' => 'application/json',
            'User-Agent' => 'payment-gateway-hub-php',
        ];
        $payload = null;
        if ($body !== null) {
            $payload = json_encode($body, JSON_THROW_ON_ERROR | JSON_UNESCAPED_SLASHES);
            $headers['Content-Type'] = 'application/json';
        }
        if ($idempotencyKey !== null) {
            $headers['Idempotency-Key'] = $idempotencyKey;
        }
        [$status, $raw, $responseHeaders] = ($this->transport ?? [$this, 'curl'])($method, $this->baseUrl . $path, $headers, $payload);
        $data = $raw === '' ? [] : json_decode($raw, true);
        if ($status >= 400) {
            $error = is_array($data) && isset($data['error']) && is_array($data['error']) ? $data['error'] : [];
            throw new HubException(
                $status,
                (string) ($error['code'] ?? 'http_error'),
                (string) ($error['message'] ?? 'HTTP ' . $status),
                isset($error['field']) ? (string) $error['field'] : null,
                $responseHeaders['x-request-id'] ?? null,
            );
        }
        if (!is_array($data)) {
            throw new HubException($status, 'invalid_response', 'the hub answered with something other than JSON');
        }
        return $data;
    }

    /**
     * @param array<string, string> $headers
     * @return array{0: int, 1: string, 2: array<string, string>}
     */
    private function curl(string $method, string $url, array $headers, ?string $body): array
    {
        $ch = curl_init($url);
        $responseHeaders = [];
        $lines = [];
        foreach ($headers as $name => $value) {
            $lines[] = $name . ': ' . $value;
        }
        curl_setopt_array($ch, [
            CURLOPT_CUSTOMREQUEST => $method,
            CURLOPT_HTTPHEADER => $lines,
            CURLOPT_RETURNTRANSFER => true,
            CURLOPT_TIMEOUT => $this->timeoutSeconds,
            CURLOPT_HEADERFUNCTION => static function ($ch, string $line) use (&$responseHeaders): int {
                $pair = explode(':', $line, 2);
                if (count($pair) === 2) {
                    $responseHeaders[strtolower(trim($pair[0]))] = trim($pair[1]);
                }
                return strlen($line);
            },
        ]);
        if ($body !== null) {
            curl_setopt($ch, CURLOPT_POSTFIELDS, $body);
        }
        $raw = curl_exec($ch);
        if ($raw === false) {
            $message = curl_error($ch);
            curl_close($ch);
            throw new HubException(0, 'network_error', $message);
        }
        $status = (int) curl_getinfo($ch, CURLINFO_RESPONSE_CODE);
        curl_close($ch);
        return [$status, (string) $raw, $responseHeaders];
    }

    /** @param array<string, scalar|null> $filters */
    private static function query(array $filters): string
    {
        $filters = array_filter($filters, static fn ($v) => $v !== null && $v !== '');
        return $filters === [] ? '' : '?' . http_build_query($filters, '', '&', PHP_QUERY_RFC3986);
    }
}
