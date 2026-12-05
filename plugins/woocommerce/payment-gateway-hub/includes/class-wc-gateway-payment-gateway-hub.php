<?php

declare(strict_types=1);

use PaymentGatewayHub\Client;
use PaymentGatewayHub\HubException;
use PaymentGatewayHub\InvalidSignatureException;
use PaymentGatewayHub\Webhook;

/**
 * Creates a hub payment for each order and sends the customer to the hub's
 * payment page (VA number, QRIS code, e-wallet link). The hub's webhooks
 * complete or fail the order; refunds made in WooCommerce go through the hub.
 *
 * Set your merchant's webhook URL in the hub to
 * https://your-shop.example/?wc-api=payment_gateway_hub
 */
class WC_Gateway_Payment_Gateway_Hub extends WC_Payment_Gateway
{
    private const ORDER_PREFIX = 'WC-';
    private const META_PAYMENT = '_hub_payment_id';

    /** @var null|Client replaced in tests */
    public $client;

    public function __construct()
    {
        $this->id = 'payment_gateway_hub';
        $this->method_title = 'Payment Gateway Hub';
        $this->method_description = 'Virtual accounts, QRIS, e-wallets and retail outlets through your Payment Gateway Hub.';
        $this->has_fields = true;
        $this->supports = ['products', 'refunds'];

        $this->init_form_fields();
        $this->init_settings();
        $this->title = $this->get_option('title');
        $this->description = $this->get_option('description');

        add_action('woocommerce_update_options_payment_gateways_' . $this->id, [$this, 'process_admin_options']);
        add_action('woocommerce_api_payment_gateway_hub', [$this, 'handle_webhook']);
    }

    public function init_form_fields(): void
    {
        $this->form_fields = [
            'enabled' => ['title' => 'Enable', 'type' => 'checkbox', 'label' => 'Accept payments through Payment Gateway Hub', 'default' => 'no'],
            'title' => ['title' => 'Title', 'type' => 'text', 'default' => 'Transfer bank, QRIS & e-wallet'],
            'description' => ['title' => 'Description', 'type' => 'textarea', 'default' => 'Bayar dengan virtual account, QRIS atau e-wallet.'],
            'hub_url' => ['title' => 'Hub URL', 'type' => 'text', 'description' => 'For example https://pay.example.com'],
            'api_key' => ['title' => 'API key', 'type' => 'password'],
            'webhook_secret' => ['title' => 'Webhook secret', 'type' => 'password', 'description' => 'Set the hub webhook URL to ' . esc_html(home_url('/?wc-api=payment_gateway_hub'))],
            'channels' => [
                'title' => 'Channels',
                'type' => 'textarea',
                'description' => 'One per line: method/channel|Label',
                'default' => "qris/qris|QRIS\nvirtual_account/bca|BCA Virtual Account\nvirtual_account/bni|BNI Virtual Account\nvirtual_account/bri|BRI Virtual Account\nvirtual_account/mandiri|Mandiri Bill Payment\newallet/ovo|OVO\nretail_outlet/alfamart|Alfamart",
            ],
            'provider' => ['title' => 'Provider', 'type' => 'text', 'description' => 'Leave empty to let the hub\'s routing choose; "test" for test mode.', 'default' => ''],
        ];
    }

    /** @return array<string, string> "method/channel" => label */
    public function channels(): array
    {
        $out = [];
        foreach (preg_split('/\R/', (string) $this->get_option('channels')) ?: [] as $line) {
            $line = trim($line);
            if ($line === '' || !str_contains($line, '/')) {
                continue;
            }
            [$key, $label] = array_pad(explode('|', $line, 2), 2, '');
            $out[trim($key)] = trim($label) !== '' ? trim($label) : trim($key);
        }
        return $out;
    }

    public function payment_fields(): void
    {
        if ($this->description) {
            echo wpautop(wp_kses_post($this->description));
        }
        echo '<select name="hub_channel" required>';
        foreach ($this->channels() as $key => $label) {
            printf('<option value="%s">%s</option>', esc_attr($key), esc_html($label));
        }
        echo '</select>';
    }

    public function client(): Client
    {
        return $this->client ??= new Client((string) $this->get_option('hub_url'), (string) $this->get_option('api_key'));
    }

    /** @return array{result: string, redirect?: string} */
    public function process_payment($order_id)
    {
        $order = wc_get_order($order_id);
        $choice = isset($_POST['hub_channel']) ? sanitize_text_field(wp_unslash($_POST['hub_channel'])) : '';
        if (!array_key_exists($choice, $this->channels())) {
            wc_add_notice('Choose a payment method.', 'error');
            return ['result' => 'failure'];
        }
        if ($order->get_currency() !== 'IDR') {
            wc_add_notice('This payment method accepts Indonesian rupiah only.', 'error');
            return ['result' => 'failure'];
        }
        [$method, $channel] = explode('/', $choice, 2);
        $params = [
            // One payment per order and channel: choosing another channel
            // after going back starts a new payment instead of a conflict.
            'order_id' => self::ORDER_PREFIX . $order->get_id() . '-' . substr(md5($choice), 0, 6),
            'method' => $method,
            'channel' => $channel,
            'amount' => (int) round((float) $order->get_total()),
            'description' => 'Order #' . $order->get_order_number(),
            'customer' => array_filter([
                'name' => trim($order->get_billing_first_name() . ' ' . $order->get_billing_last_name()),
                'email' => $order->get_billing_email(),
                'phone' => $order->get_billing_phone(),
            ]),
            'return_url' => $this->get_return_url($order),
        ];
        if ($this->get_option('provider') !== '') {
            $params['provider'] = $this->get_option('provider');
        }
        try {
            $payment = $this->client()->createPayment($params, $params['order_id']);
        } catch (HubException $e) {
            wc_add_notice('The payment could not be started. Please try another method.', 'error');
            $order->add_order_note('Payment Gateway Hub: ' . $e->getMessage());
            return ['result' => 'failure'];
        }
        if (($payment['status'] ?? '') === 'failed') {
            wc_add_notice('The payment was declined. Please try another method.', 'error');
            return ['result' => 'failure'];
        }
        $order->update_meta_data(self::META_PAYMENT, $payment['id']);
        $order->update_status('on-hold', sprintf('Awaiting %s payment %s.', $choice, $payment['id']));
        $order->save();
        WC()->cart->empty_cart();

        $redirect = $payment['action']['redirect_url'] ?? '';
        return ['result' => 'success', 'redirect' => $redirect !== '' ? $redirect : ($payment['status_url'] ?? $this->get_return_url($order))];
    }

    public function process_refund($order_id, $amount = null, $reason = '')
    {
        $order = wc_get_order($order_id);
        $paymentId = (string) $order->get_meta(self::META_PAYMENT);
        if ($paymentId === '' || !$order->is_paid()) {
            return new WP_Error('hub_refund', 'This order has no paid hub payment.');
        }
        $rupiah = (int) round((float) $amount);
        try {
            $this->client()->refundPayment($paymentId, $rupiah > 0 ? $rupiah : null, $reason !== '' ? $reason : null,
                'WC-refund-' . $order->get_id() . '-' . count($order->get_refunds()) . '-' . $rupiah);
        } catch (HubException $e) {
            return new WP_Error('hub_refund', $e->getMessage());
        }
        $order->add_order_note(sprintf('Refund of Rp %s sent through Payment Gateway Hub.', number_format($rupiah, 0, ',', '.')));
        return true;
    }

    /** Handles POST /?wc-api=payment_gateway_hub. */
    public function handle_webhook(): void
    {
        [$status, $message] = $this->apply_webhook(
            (string) file_get_contents('php://input'),
            isset($_SERVER['HTTP_X_HUB_SIGNATURE']) ? (string) $_SERVER['HTTP_X_HUB_SIGNATURE'] : null,
        );
        status_header($status);
        echo esc_html($message);
        exit;
    }

    /**
     * Applies one webhook; split from handle_webhook for tests.
     *
     * @return array{0: int, 1: string} HTTP status and message
     */
    public function apply_webhook(string $body, ?string $signature): array
    {
        try {
            $event = Webhook::verify($body, $signature, (string) $this->get_option('webhook_secret'));
        } catch (InvalidSignatureException | JsonException) {
            return [400, 'invalid signature'];
        }
        $payment = (array) ($event['data'] ?? []);
        if (!preg_match('/^' . self::ORDER_PREFIX . '(\d+)-/', (string) ($payment['order_id'] ?? ''), $m)) {
            return [200, 'not a WooCommerce payment'];
        }
        $order = wc_get_order((int) $m[1]);
        if (!$order || $order->get_payment_method() !== $this->id) {
            return [200, 'unknown order'];
        }

        switch ($event['type'] ?? '') {
            case 'payment.paid':
                if ($order->is_paid()) {
                    return [200, 'already paid'];
                }
                $expected = (int) round((float) $order->get_total());
                if ((int) ($payment['amount'] ?? 0) !== $expected) {
                    $order->update_status('on-hold', sprintf('Hub payment %s paid Rp %d but the order total is Rp %d: check before shipping.', $payment['id'], $payment['amount'] ?? 0, $expected));
                    return [200, 'amount mismatch'];
                }
                $order->update_meta_data(self::META_PAYMENT, $payment['id']);
                $order->payment_complete((string) $payment['id']);
                $order->add_order_note(sprintf('Paid through %s (%s/%s), hub payment %s.', $payment['provider'] ?? '', $payment['method'] ?? '', $payment['channel'] ?? '', $payment['id']));
                return [200, 'paid'];

            case 'payment.failed':
            case 'payment.expired':
            case 'payment.cancelled':
                // Only the order's latest payment decides: an older one the
                // customer abandoned for another channel may expire later.
                if ($order->is_paid() || $order->get_meta(self::META_PAYMENT) !== ($payment['id'] ?? null)) {
                    return [200, 'ignored'];
                }
                $order->update_status('failed', sprintf('Hub payment %s %s (%s).', $payment['id'], substr((string) $event['type'], 8), $payment['failure_reason'] ?? ''));
                return [200, 'failed'];

            case 'payment.refunded':
            case 'payment.partially_refunded':
                $order->add_order_note(sprintf('Hub reports Rp %s refunded in total.', number_format((int) ($payment['refunded_amount'] ?? 0), 0, ',', '.')));
                return [200, 'noted'];
        }
        return [200, 'ignored'];
    }
}
