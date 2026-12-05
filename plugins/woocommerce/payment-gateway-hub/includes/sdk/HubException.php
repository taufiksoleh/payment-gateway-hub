<?php

declare(strict_types=1);

namespace PaymentGatewayHub;

/** An error answer from the hub, or a failed request. */
final class HubException extends \RuntimeException
{
    public function __construct(
        public readonly int $status,
        public readonly string $errorCode,
        string $message,
        public readonly ?string $field = null,
        public readonly ?string $requestId = null,
    ) {
        parent::__construct(sprintf('hub: %d %s: %s%s', $status, $errorCode, $message, $field ? " ($field)" : ''));
    }
}
