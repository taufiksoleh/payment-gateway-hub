<?php

return [
    // The hub's base URL, e.g. https://pay.example.com
    'url' => env('HUB_URL'),

    // Your merchant API key.
    'api_key' => env('HUB_API_KEY'),

    // Signs the webhooks the hub sends you (shown when the merchant is
    // created, or after rotating it in the console).
    'webhook_secret' => env('HUB_WEBHOOK_SECRET'),

    // Where the hub posts webhooks; set your merchant's webhook_url to
    // https://your-app.example/{webhook_path}. Null turns the route off.
    'webhook_path' => env('HUB_WEBHOOK_PATH', 'hub/webhook'),

    // How old a webhook's signature may be, in seconds.
    'webhook_tolerance' => 300,

    'timeout' => 30,
];
