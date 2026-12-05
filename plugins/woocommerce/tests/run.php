<?php

// Exercises the gateway with small stand-ins for WordPress and WooCommerce:
// php tests/run.php

declare(strict_types=1);

const ABSPATH = '/';

// --- WordPress and WooCommerce stand-ins ---
$GLOBALS['notices'] = [];
$GLOBALS['orders'] = [];
function add_action(...$a): void {}
function add_filter(...$a): void {}
function esc_html($s) { return htmlspecialchars((string) $s, ENT_QUOTES); }
function esc_attr($s) { return htmlspecialchars((string) $s, ENT_QUOTES); }
function wp_kses_post($s) { return $s; }
function wpautop($s) { return "<p>$s</p>"; }
function home_url($p = '') { return 'https://shop.test' . $p; }
function sanitize_text_field($s) { return trim(strip_tags((string) $s)); }
function wp_unslash($s) { return $s; }
function wc_add_notice($m, $t = 'success') { $GLOBALS['notices'][] = [$t, $m]; }
function wc_get_order($id) { return $GLOBALS['orders'][$id] ?? false; }
function WC() { return new class { public $cart; public function __construct() { $this->cart = new class { public bool $emptied = false; public function empty_cart() { $this->emptied = true; } }; } }; }
class WP_Error { public function __construct(public string $code, public string $message) {} }

class WC_Payment_Gateway
{
    public $id; public $method_title; public $method_description; public $has_fields; public $supports; public $title; public $description;
    public $form_fields = []; public $settings = [];
    public function init_settings() { foreach ($this->form_fields as $k => $f) { $this->settings[$k] ??= $f['default'] ?? ''; } }
    public function get_option($k) { return $this->settings[$k] ?? ''; }
    public function get_return_url($order) { return 'https://shop.test/checkout/order-received/' . $order->get_id(); }
}

class WC_Order
{
    public array $meta = []; public array $notes = []; public string $status = 'pending'; public ?string $transaction = null; public array $refunds = [];
    public function __construct(private int $id, private string $total, private string $currency = 'IDR', private string $method = 'payment_gateway_hub') {}
    public function get_id() { return $this->id; }
    public function get_order_number() { return (string) $this->id; }
    public function get_total() { return $this->total; }
    public function get_currency() { return $this->currency; }
    public function get_payment_method() { return $this->method; }
    public function get_billing_first_name() { return 'Budi'; }
    public function get_billing_last_name() { return 'Santoso'; }
    public function get_billing_email() { return 'budi@example.com'; }
    public function get_billing_phone() { return '081234567890'; }
    public function update_meta_data($k, $v) { $this->meta[$k] = $v; }
    public function get_meta($k) { return $this->meta[$k] ?? ''; }
    public function update_status($s, $note = '') { $this->status = $s; if ($note) { $this->notes[] = $note; } }
    public function add_order_note($n) { $this->notes[] = $n; }
    public function save() {}
    public function is_paid() { return in_array($this->status, ['processing', 'completed'], true); }
    public function payment_complete($tx) { $this->status = 'processing'; $this->transaction = $tx; }
    public function get_refunds() { return $this->refunds; }
}

require __DIR__ . '/../payment-gateway-hub/payment-gateway-hub.php';
require __DIR__ . '/../payment-gateway-hub/includes/class-wc-gateway-payment-gateway-hub.php';

use PaymentGatewayHub\Client;

$failures = 0;
function check(bool $ok, string $what): void
{
    global $failures;
    if (!$ok) {
        $failures++;
        fwrite(STDERR, "FAIL: $what\n");
    }
}

// --- a gateway talking to a stub hub ---
$requests = [];
$hubAnswer = null;
$gateway = new WC_Gateway_Payment_Gateway_Hub();
$gateway->settings = array_merge($gateway->settings, ['hub_url' => 'https://hub.test', 'api_key' => 'key_1', 'webhook_secret' => 'whsec_1']);
$gateway->client = new Client('https://hub.test', 'key_1', transport: static function ($method, $url, $headers, $body) use (&$requests, &$hubAnswer): array {
    $requests[] = ['method' => $method, 'url' => $url, 'headers' => $headers, 'body' => json_decode((string) $body, true)];
    return $hubAnswer;
});

check(count($gateway->channels()) === 7 && $gateway->channels()['virtual_account/bca'] === 'BCA Virtual Account', 'channels parsed');

// Checkout.
$GLOBALS['orders'][42] = $order = new WC_Order(42, '150000.00');
$_POST['hub_channel'] = 'virtual_account/bca';
$hubAnswer = [201, json_encode(['id' => 'pay_1', 'status' => 'pending', 'status_url' => 'https://hub.test/pay/s/pst_1', 'action' => ['virtual_account_number' => '8808']]), []];
$res = $gateway->process_payment(42);
check($res === ['result' => 'success', 'redirect' => 'https://hub.test/pay/s/pst_1'], 'checkout redirects to the status page');
$sent = $requests[0]['body'];
check(str_starts_with($sent['order_id'], 'WC-42-') && $sent['amount'] === 150000 && $sent['method'] === 'virtual_account' && $sent['channel'] === 'bca', 'payment request');
check($sent['customer']['email'] === 'budi@example.com' && $sent['return_url'] === 'https://shop.test/checkout/order-received/42', 'customer and return URL');
check($requests[0]['headers']['Idempotency-Key'] === $sent['order_id'], 'idempotency key');
check($order->status === 'on-hold' && $order->get_meta('_hub_payment_id') === 'pay_1', 'order on hold with payment id');

// A channel not offered, a non-IDR order, and a hub error.
$_POST['hub_channel'] = 'card/visa';
check($gateway->process_payment(42) === ['result' => 'failure'], 'unknown channel refused');
$GLOBALS['orders'][43] = new WC_Order(43, '10.00', 'USD');
$_POST['hub_channel'] = 'qris/qris';
check($gateway->process_payment(43) === ['result' => 'failure'], 'non-IDR refused');
$GLOBALS['orders'][44] = $order44 = new WC_Order(44, '1000.00');
$hubAnswer = [502, '{"error":{"code":"provider_error","message":"midtrans: http 500"}}', []];
check($gateway->process_payment(44) === ['result' => 'failure'] && str_contains(end($order44->notes), 'provider_error'), 'hub error shown');

// Webhooks.
function signed(string $body, string $secret = 'whsec_1'): string
{
    $t = time();
    return "t=$t,v1=" . hash_hmac('sha256', "$t.$body", $secret);
}
function event(string $type, array $payment): string
{
    return json_encode(['id' => 'evt_' . $type, 'type' => $type, 'created_at' => '2026-12-05T00:00:00Z', 'data' => $payment]);
}
$paid = event('payment.paid', ['id' => 'pay_1', 'order_id' => $sent['order_id'], 'amount' => 150000, 'provider' => 'midtrans', 'method' => 'virtual_account', 'channel' => 'bca']);
check($gateway->apply_webhook($paid, signed($paid, 'wrong'))[0] === 400, 'bad signature refused');
check($gateway->apply_webhook($paid, null)[0] === 400, 'missing signature refused');
check($gateway->apply_webhook($paid, signed($paid)) === [200, 'paid'] && $order->status === 'processing' && $order->transaction === 'pay_1', 'paid completes the order');
check($gateway->apply_webhook($paid, signed($paid)) === [200, 'already paid'], 'repeat is harmless');

$expired = event('payment.expired', ['id' => 'pay_1', 'order_id' => $sent['order_id']]);
check($gateway->apply_webhook($expired, signed($expired)) === [200, 'ignored'] && $order->status === 'processing', 'a paid order is never failed');

$GLOBALS['orders'][45] = $order45 = new WC_Order(45, '50000');
$order45->update_meta_data('_hub_payment_id', 'pay_new');
$old = event('payment.expired', ['id' => 'pay_old', 'order_id' => 'WC-45-abcdef']);
check($gateway->apply_webhook($old, signed($old)) === [200, 'ignored'] && $order45->status === 'pending', 'an abandoned payment does not fail the order');
$new = event('payment.expired', ['id' => 'pay_new', 'order_id' => 'WC-45-123456', 'failure_reason' => 'expired']);
check($gateway->apply_webhook($new, signed($new)) === [200, 'failed'] && $order45->status === 'failed', 'the latest payment expiring fails the order');

$GLOBALS['orders'][46] = $order46 = new WC_Order(46, '90000');
$short = event('payment.paid', ['id' => 'pay_46', 'order_id' => 'WC-46-aaaaaa', 'amount' => 1000]);
check($gateway->apply_webhook($short, signed($short)) === [200, 'amount mismatch'] && !$order46->is_paid(), 'wrong amount is held');

$GLOBALS['orders'][47] = new WC_Order(47, '1000', 'IDR', 'cod');
$other = event('payment.paid', ['id' => 'pay_47', 'order_id' => 'WC-47-aaaaaa', 'amount' => 1000]);
check($gateway->apply_webhook($other, signed($other)) === [200, 'unknown order'], 'other gateways\' orders untouched');
$api = event('payment.paid', ['id' => 'pay_x', 'order_id' => 'INV-1', 'amount' => 1000]);
check($gateway->apply_webhook($api, signed($api)) === [200, 'not a WooCommerce payment'], 'non-WooCommerce payments ignored');

// Refunds.
$requests = [];
$hubAnswer = [200, json_encode(['id' => 'pay_1', 'status' => 'partially_refunded']), []];
check($gateway->process_refund(42, '50000.00', 'damaged') === true, 'refund');
check($requests[0]['url'] === 'https://hub.test/v1/payments/pay_1/refunds' && $requests[0]['body'] === ['amount' => 50000, 'reason' => 'damaged'], 'refund request');
check(str_starts_with($requests[0]['headers']['Idempotency-Key'], 'WC-refund-42-'), 'refund idempotency key');
check($gateway->process_refund(45, '1000', '') instanceof WP_Error, 'unpaid order cannot be refunded');

ob_start();
$gateway->payment_fields();
$html = ob_get_clean();
check(str_contains($html, 'value="qris/qris"') && str_contains($html, 'BCA Virtual Account'), 'payment fields');

// Against a real hub: a test-mode checkout, then the hub's own payment.paid
// payload applied to the order.
$base = getenv('HUB_URL');
$admin = getenv('HUB_ADMIN_TOKEN');
if ($base && $admin) {
    $merchant = (new Client($base, $admin))->request('POST', '/v1/merchants', ['name' => 'WooCommerce test']);
    $live = new WC_Gateway_Payment_Gateway_Hub();
    $live->settings = array_merge($live->settings, ['hub_url' => $base, 'api_key' => $merchant['api_key'], 'webhook_secret' => $merchant['webhook_secret'], 'provider' => 'test']);
    $live->client()->request('PUT', '/v1/gateways/test', ['environment' => 'sandbox']);
    $id = random_int(100000, 999999);
    $GLOBALS['orders'][$id] = $liveOrder = new WC_Order($id, '125000.00');
    $_POST['hub_channel'] = 'qris/qris';
    $res = $live->process_payment($id);
    check($res['result'] === 'success' && str_contains($res['redirect'], '/status/pst_'), 'live checkout: ' . json_encode($res));
    $paymentId = $liveOrder->get_meta('_hub_payment_id');
    $live->client()->simulatePayment($paymentId, 'paid');
    $hook = $live->client()->paymentEvents($paymentId)[0];
    $body = json_encode($live->client()->request('GET', '/v1/webhooks/' . $hook['id'])['payload'], JSON_UNESCAPED_SLASHES);
    check($live->apply_webhook($body, signed($body, $merchant['webhook_secret'])) === [200, 'paid'] && $liveOrder->is_paid(), 'live webhook completes the order');
    check($live->process_refund($id, '25000', 'test') === true, 'live refund');
    check($live->client()->getPayment($paymentId)['refunded_amount'] === 25000, 'live refund amount');
    echo "live hub: checked\n";
}

if ($failures > 0) {
    exit(1);
}
echo "OK\n";
