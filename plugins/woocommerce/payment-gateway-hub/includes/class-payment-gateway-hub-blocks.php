<?php

declare(strict_types=1);

use Automattic\WooCommerce\Blocks\Payments\Integrations\AbstractPaymentMethodType;

/**
 * Shows the gateway in the block checkout. The channel the customer picks is
 * sent as payment data "hub_channel", which WooCommerce passes to
 * process_payment() in $_POST, as the classic checkout does.
 */
final class Payment_Gateway_Hub_Blocks extends AbstractPaymentMethodType
{
    protected $name = 'payment_gateway_hub';

    public function __construct(private string $scriptUrl)
    {
    }

    public function initialize(): void
    {
        $this->settings = (array) get_option('woocommerce_payment_gateway_hub_settings', []);
    }

    public function is_active(): bool
    {
        return ($this->settings['enabled'] ?? 'no') === 'yes';
    }

    /** @return string[] */
    public function get_payment_method_script_handles(): array
    {
        wp_register_script(
            'payment-gateway-hub-blocks',
            $this->scriptUrl,
            ['wc-blocks-registry', 'wc-settings', 'wp-element', 'wp-html-entities'],
            '0.1.0',
            true
        );
        return ['payment-gateway-hub-blocks'];
    }

    /** @return array<string, mixed> */
    public function get_payment_method_data(): array
    {
        $gateway = WC()->payment_gateways()->payment_gateways()['payment_gateway_hub'] ?? null;
        $channels = [];
        if ($gateway instanceof WC_Gateway_Payment_Gateway_Hub) {
            foreach ($gateway->channels() as $value => $label) {
                $channels[] = ['value' => $value, 'label' => $label];
            }
        }
        return [
            'title' => $this->settings['title'] ?? 'Payment Gateway Hub',
            'description' => $this->settings['description'] ?? '',
            'channels' => $channels,
            'supports' => $gateway ? array_values(array_filter($gateway->supports, [$gateway, 'supports'])) : ['products'],
        ];
    }
}
