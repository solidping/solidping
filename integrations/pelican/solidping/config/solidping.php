<?php

return [
    'url' => env('SOLIDPING_URL', 'https://solidping.io'),
    'organization' => env('SOLIDPING_ORGANIZATION', ''),
    'token' => env('SOLIDPING_TOKEN', ''),
    'follow' => (bool) env('SOLIDPING_FOLLOW', true),
    'private_location' => env('SOLIDPING_PRIVATE_LOCATION', ''),

    // Written by the plugin, not by a person.
    'check_slug' => env('SOLIDPING_CHECK_SLUG', 'pelican-panel'),
    'check_uid' => env('SOLIDPING_CHECK_UID', ''),
    'api_key_id' => env('SOLIDPING_API_KEY_ID', ''),
    'applied_location' => env('SOLIDPING_APPLIED_LOCATION', ''),
];
