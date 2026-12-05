<?php

declare(strict_types=1);

namespace PaymentGatewayHub\Laravel\Http;

use Illuminate\Contracts\Events\Dispatcher;
use Illuminate\Http\Request;
use Illuminate\Http\Response;
use PaymentGatewayHub\InvalidSignatureException;
use PaymentGatewayHub\Laravel\Events\HubWebhookReceived;
use PaymentGatewayHub\Webhook;

/**
 * Verifies a hub webhook and dispatches HubWebhookReceived. Listeners run
 * before the answer; if one throws, the hub gets a 500 and retries, so
 * listeners must tolerate the same event twice (de-duplicate on its id).
 */
final class WebhookController
{
    public function __invoke(Request $request, Dispatcher $events): Response
    {
        $secret = (string) config('hub.webhook_secret');
        if ($secret === '') {
            return new Response('webhook secret not configured', 500);
        }
        try {
            $event = Webhook::verify(
                $request->getContent(),
                $request->header(Webhook::SIGNATURE_HEADER),
                $secret,
                (int) config('hub.webhook_tolerance', 300),
            );
        } catch (InvalidSignatureException | \JsonException) {
            return new Response('invalid signature', 400);
        }
        $events->dispatch(new HubWebhookReceived($event));
        return new Response('', 204);
    }
}
