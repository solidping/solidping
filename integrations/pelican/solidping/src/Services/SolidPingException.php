<?php

namespace SolidPing\Pelican\Services;

use RuntimeException;

/** A failed call to SolidPing. The message never holds a token or a key. */
class SolidPingException extends RuntimeException
{
    public const UNREACHABLE = 'unreachable';

    public const REDIRECT = 'redirect';

    public const NOT_SOLIDPING = 'not_solidping';

    public const REFUSED = 'refused';

    public const FORBIDDEN = 'forbidden';

    public const WRONG_ORGANIZATION = 'wrong_organization';

    public const UNKNOWN_ORGANIZATION = 'unknown_organization';

    public const NOT_ADMIN = 'not_admin';

    public const NOT_FOUND = 'not_found';

    public const ERROR = 'error';

    public const INVALID_URL = 'invalid_url';

    public const NOT_CONFIGURED = 'not_configured';

    public const NOT_CONNECTED = 'not_connected';

    public const FOREIGN_CHECK = 'foreign_check';

    /** @param array<string, string> $replace */
    public function __construct(public readonly string $reason, array $replace = [])
    {
        $key = $reason === self::FORBIDDEN ? self::NOT_ADMIN : $reason;

        parent::__construct(trans("solidping::strings.errors.$key", $replace));
    }
}
