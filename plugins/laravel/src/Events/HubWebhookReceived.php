<?php

declare(strict_types=1);

namespace PaymentGatewayHub\Laravel\Events;

/**
 * A verified webhook from the hub. $event['type'] is payment.paid,
 * payment.failed, payment.expired, payment.refunded and so on;
 * $event['data'] is the payment right after the change.
 */
final class HubWebhookReceived
{
    /** @param array<string, mixed> $event */
    public function __construct(public readonly array $event)
    {
    }

    public function id(): string
    {
        return (string) $this->event['id'];
    }

    public function type(): string
    {
        return (string) $this->event['type'];
    }

    /** @return array<string, mixed> */
    public function payment(): array
    {
        return (array) ($this->event['data'] ?? []);
    }
}
