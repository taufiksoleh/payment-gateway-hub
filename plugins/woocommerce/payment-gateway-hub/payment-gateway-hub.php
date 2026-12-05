<?php
/**
 * Plugin Name: Payment Gateway Hub for WooCommerce
 * Description: Accept virtual accounts, QRIS, e-wallets and retail outlets through Payment Gateway Hub, with your own Midtrans, Xendit or DOKU accounts behind it.
 * Version: 0.1.0
 * Requires PHP: 8.1
 * Requires Plugins: woocommerce
 * License: MIT
 */

declare(strict_types=1);

if (!defined('ABSPATH')) {
    exit;
}

// The PHP SDK, bundled so the plugin needs no Composer. Keep in step with
// sdk/php/src (CI checks).
foreach (['HubException', 'InvalidSignatureException', 'Webhook', 'Client'] as $pgh_class) {
    if (!class_exists('PaymentGatewayHub\\' . $pgh_class, false)) {
        require_once __DIR__ . '/includes/sdk/' . $pgh_class . '.php';
    }
}

add_action('plugins_loaded', static function (): void {
    if (!class_exists('WC_Payment_Gateway')) {
        return;
    }
    require_once __DIR__ . '/includes/class-wc-gateway-payment-gateway-hub.php';
    add_filter('woocommerce_payment_gateways', static function (array $gateways): array {
        $gateways[] = 'WC_Gateway_Payment_Gateway_Hub';
        return $gateways;
    });
});
