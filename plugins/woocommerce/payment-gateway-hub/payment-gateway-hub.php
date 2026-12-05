<?php
/**
 * Plugin Name: Payment Gateway Hub for WooCommerce
 * Description: Accept virtual accounts, QRIS, e-wallets and retail outlets through Payment Gateway Hub, with your own vendor accounts (Midtrans, Xendit, DOKU, Tripay, Duitku, iPaymu, Faspay) behind it.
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

// The gateway stores its data with order methods, so it works with
// WooCommerce's order tables (HPOS), and it has a block checkout integration.
add_action('before_woocommerce_init', static function (): void {
    if (class_exists(\Automattic\WooCommerce\Utilities\FeaturesUtil::class)) {
        \Automattic\WooCommerce\Utilities\FeaturesUtil::declare_compatibility('custom_order_tables', __FILE__, true);
        \Automattic\WooCommerce\Utilities\FeaturesUtil::declare_compatibility('cart_checkout_blocks', __FILE__, true);
    }
});

// The block checkout, WooCommerce's default since 8.3, lists only gateways
// that register a block integration.
add_action('woocommerce_blocks_loaded', static function (): void {
    if (!class_exists(\Automattic\WooCommerce\Blocks\Payments\Integrations\AbstractPaymentMethodType::class)) {
        return;
    }
    require_once __DIR__ . '/includes/class-payment-gateway-hub-blocks.php';
    add_action('woocommerce_blocks_payment_method_type_registration', static function ($registry): void {
        $registry->register(new Payment_Gateway_Hub_Blocks(plugins_url('assets/blocks.js', __FILE__)));
    });
});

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
