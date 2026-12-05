<?php

declare(strict_types=1);

namespace PaymentGatewayHub\Laravel;

use Illuminate\Support\Facades\Route;
use Illuminate\Support\ServiceProvider;
use PaymentGatewayHub\Client;
use PaymentGatewayHub\Laravel\Http\WebhookController;

final class HubServiceProvider extends ServiceProvider
{
    public function register(): void
    {
        $this->mergeConfigFrom(__DIR__ . '/../config/hub.php', 'hub');
        $this->app->singleton(Client::class, static function ($app): Client {
            $config = $app['config']['hub'];
            if (empty($config['url']) || empty($config['api_key'])) {
                throw new \RuntimeException('Set HUB_URL and HUB_API_KEY (config/hub.php) to use the Payment Gateway Hub client.');
            }
            return new Client($config['url'], $config['api_key'], (int) ($config['timeout'] ?? 30));
        });
        $this->app->alias(Client::class, 'hub');
    }

    public function boot(): void
    {
        $this->publishes([__DIR__ . '/../config/hub.php' => config_path('hub.php')], 'hub-config');

        $path = $this->app['config']['hub.webhook_path'];
        if ($path) {
            // No "web" middleware group: the hub can't send a CSRF token; the
            // signature check stands in for it.
            Route::post($path, WebhookController::class)->name('hub.webhook');
        }
    }
}
