<?php

declare(strict_types=1);

namespace PaymentGatewayHub;

/** Verifies the webhooks the hub sends. */
final class Webhook
{
    public const SIGNATURE_HEADER = 'X-Hub-Signature';

    /**
     * Checks the X-Hub-Signature header against the raw request body and
     * returns the event as an array. Pass the body exactly as received, for
     * example file_get_contents('php://input').
     *
     * @return array<string, mixed>
     * @throws InvalidSignatureException
     */
    public static function verify(string $rawBody, ?string $header, string $secret, int $toleranceSeconds = 300, ?int $now = null): array
    {
        $now ??= time();
        $timestamp = null;
        $signatures = [];
        foreach (explode(',', (string) $header) as $part) {
            $pair = explode('=', trim($part), 2);
            if (count($pair) !== 2) {
                continue;
            }
            if ($pair[0] === 't') {
                $timestamp = $pair[1];
            } elseif ($pair[0] === 'v1') {
                $signatures[] = strtolower($pair[1]);
            }
        }
        if ($timestamp === null || !ctype_digit($timestamp) || $signatures === []) {
            throw new InvalidSignatureException('missing timestamp or signature');
        }
        if (abs($now - (int) $timestamp) > $toleranceSeconds) {
            throw new InvalidSignatureException('timestamp outside the tolerance');
        }
        $expected = hash_hmac('sha256', $timestamp . '.' . $rawBody, $secret);
        foreach ($signatures as $signature) {
            if (hash_equals($expected, $signature)) {
                $event = json_decode($rawBody, true, 512, JSON_THROW_ON_ERROR);
                if (!is_array($event)) {
                    throw new InvalidSignatureException('body is not an event');
                }
                return $event;
            }
        }
        throw new InvalidSignatureException('signature does not match');
    }
}
