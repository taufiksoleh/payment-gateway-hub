<?php

// Dependency-free tests: php tests/run.php. With HUB_URL and HUB_ADMIN_TOKEN
// set, also runs the test-mode flow against a real hub.

declare(strict_types=1);

spl_autoload_register(static function (string $class): void {
    $prefix = 'PaymentGatewayHub\\';
    if (str_starts_with($class, $prefix)) {
        require __DIR__ . '/../src/' . substr($class, strlen($prefix)) . '.php';
    }
});

use PaymentGatewayHub\Client;
use PaymentGatewayHub\HubException;
use PaymentGatewayHub\InvalidSignatureException;
use PaymentGatewayHub\Webhook;

$failures = 0;
function check(bool $ok, string $what): void
{
    global $failures;
    if (!$ok) {
        $failures++;
        fwrite(STDERR, "FAIL: $what\n");
    }
}

// Webhook vectors shared with the other SDKs.
$v = json_decode(file_get_contents(__DIR__ . '/../../testdata/webhook-vectors.json'), true, 512, JSON_THROW_ON_ERROR);
foreach ($v['cases'] as $c) {
    try {
        $event = Webhook::verify($v['body'], $c['header'], $v['secret'], $v['tolerance_seconds'], $c['now']);
        check($c['valid'] && $event['id'] === 'evt_1', 'vector: ' . $c['name']);
    } catch (InvalidSignatureException) {
        check(!$c['valid'], 'vector: ' . $c['name']);
    }
}
try {
    Webhook::verify($v['body'], $v['header'], 'wrong', 300, $v['timestamp']);
    check(false, 'wrong secret accepted');
} catch (InvalidSignatureException) {
}

// Requests and errors through a stub transport.
$seen = [];
$client = new Client('https://hub.test/', 'key_1', transport: static function (string $method, string $url, array $headers, ?string $body) use (&$seen): array {
    $seen[] = compact('method', 'url', 'headers', 'body');
    if ($method === 'POST' && $url === 'https://hub.test/v1/payments') {
        return [201, '{"id":"pay_1","status":"pending","action":{}}', []];
    }
    if (str_starts_with($url, 'https://hub.test/v1/payments?')) {
        return [200, '{"payments":[]}', []];
    }
    return [422, '{"error":{"code":"invalid_input","message":"amount: must be positive","field":"amount"}}', ['x-request-id' => 'req_1']];
});
$p = $client->createPayment(['order_id' => 'INV-1', 'method' => 'qris', 'channel' => 'qris', 'amount' => 1000], 'INV-1');
check($p['id'] === 'pay_1', 'create');
check($seen[0]['headers']['Authorization'] === 'Bearer key_1' && $seen[0]['headers']['Idempotency-Key'] === 'INV-1', 'headers');
check($seen[0]['body'] === '{"order_id":"INV-1","method":"qris","channel":"qris","amount":1000}', 'body');
$client->listPayments(['status' => 'paid', 'limit' => 5, 'cursor' => null]);
check($seen[1]['url'] === 'https://hub.test/v1/payments?status=paid&limit=5', 'query: ' . $seen[1]['url']);
try {
    $client->refundPayment('pay/1');
    check(false, 'error not thrown');
} catch (HubException $e) {
    check($e->status === 422 && $e->errorCode === 'invalid_input' && $e->field === 'amount' && $e->requestId === 'req_1', 'error fields');
    check($seen[2]['url'] === 'https://hub.test/v1/payments/pay%2F1/refunds' && $seen[2]['body'] === '{}', 'refund request');
}

// Against a real hub.
$base = getenv('HUB_URL');
$admin = getenv('HUB_ADMIN_TOKEN');
if ($base && $admin) {
    $merchant = (new Client($base, $admin))->request('POST', '/v1/merchants', ['name' => 'PHP SDK test']);
    $hub = new Client($base, $merchant['api_key']);
    $hub->request('PUT', '/v1/gateways/test', ['environment' => 'sandbox']);
    $order = 'PHP-' . hrtime(true);
    $p = $hub->createPayment(['order_id' => $order, 'provider' => 'test', 'method' => 'virtual_account', 'channel' => 'bni', 'amount' => 125000], $order);
    check($p['status'] === 'pending' && $p['action']['virtual_account_number'] !== '', 'live create');
    $p = $hub->simulatePayment($p['id'], 'paid');
    check($p['status'] === 'paid', 'live simulate');
    $p = $hub->refundPayment($p['id'], 25000, 'test', $order . '-r');
    check($p['status'] === 'partially_refunded', 'live refund');
    check(count($hub->paymentEvents($p['id'])) === 2, 'live events');
    check(count($hub->listPayments(['order_id' => $order])['payments']) === 1, 'live list');
    try {
        $hub->simulatePayment($p['id'], 'paid');
        check(false, 'live second simulate');
    } catch (HubException $e) {
        check($e->errorCode === 'invalid_state', 'live second simulate code');
    }
    echo "live hub: checked\n";
}

if ($failures > 0) {
    exit(1);
}
echo "OK\n";
