<?php

declare(strict_types=1);

namespace PaymentGatewayHub\Laravel\Facades;

use Illuminate\Support\Facades\Facade;
use PaymentGatewayHub\Client;

/**
 * @method static array createPayment(array $params, ?string $idempotencyKey = null)
 * @method static array getPayment(string $id)
 * @method static array listPayments(array $filters = [])
 * @method static array refundPayment(string $id, ?int $amount = null, ?string $reason = null, ?string $idempotencyKey = null)
 * @method static array syncPayment(string $id)
 * @method static array simulatePayment(string $id, string $status, ?string $failureReason = null)
 * @method static array createPaymentLink(array $params)
 *
 * @see Client
 */
final class Hub extends Facade
{
    protected static function getFacadeAccessor(): string
    {
        return Client::class;
    }
}
