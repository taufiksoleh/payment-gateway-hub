<?php

declare(strict_types=1);

namespace PaymentGatewayHub\Laravel\Tests;

use Illuminate\Support\Facades\Event;
use Orchestra\Testbench\TestCase;
use PaymentGatewayHub\Client;
use PaymentGatewayHub\Laravel\Events\HubWebhookReceived;
use PaymentGatewayHub\Laravel\Facades\Hub;
use PaymentGatewayHub\Laravel\HubServiceProvider;

final class WebhookTest extends TestCase
{
    protected function getPackageProviders($app): array
    {
        return [HubServiceProvider::class];
    }

    protected function defineEnvironment($app): void
    {
        $app['config']->set('hub.url', 'https://hub.test');
        $app['config']->set('hub.api_key', 'key_1');
        $app['config']->set('hub.webhook_secret', 'whsec_test');
    }

    private function signed(string $body, string $secret = 'whsec_test', ?int $t = null): string
    {
        $t ??= time();
        return "t=$t,v1=" . hash_hmac('sha256', "$t.$body", $secret);
    }

    public function test_verified_webhook_dispatches_event(): void
    {
        Event::fake([HubWebhookReceived::class]);
        $body = '{"id":"evt_1","type":"payment.paid","data":{"id":"pay_1","order_id":"INV-1","status":"paid"}}';
        $this->call('POST', '/hub/webhook', [], [], [], ['HTTP_X_HUB_SIGNATURE' => $this->signed($body), 'CONTENT_TYPE' => 'application/json'], $body)
            ->assertNoContent();
        Event::assertDispatched(HubWebhookReceived::class, fn (HubWebhookReceived $e) => $e->type() === 'payment.paid' && $e->payment()['order_id'] === 'INV-1' && $e->id() === 'evt_1');
    }

    public function test_bad_signatures_are_rejected(): void
    {
        Event::fake([HubWebhookReceived::class]);
        $body = '{"id":"evt_1","type":"payment.paid","data":{}}';
        foreach ([$this->signed($body, 'other secret'), $this->signed($body, 'whsec_test', time() - 3600), '', 'garbage'] as $header) {
            $this->call('POST', '/hub/webhook', [], [], [], ['HTTP_X_HUB_SIGNATURE' => $header], $body)->assertStatus(400);
        }
        Event::assertNotDispatched(HubWebhookReceived::class);
    }

    public function test_client_is_configured(): void
    {
        $this->assertInstanceOf(Client::class, $this->app->make(Client::class));
        $this->assertSame($this->app->make(Client::class), Hub::getFacadeRoot());
    }
}
