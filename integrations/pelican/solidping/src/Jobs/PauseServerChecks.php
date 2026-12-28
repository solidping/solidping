<?php

namespace SolidPing\Pelican\Jobs;

use SolidPing\Pelican\Services\Connection;

/** Pauses the checks of a deleted server. Carries the UUID: the model is gone. */
class PauseServerChecks extends SolidPingJob
{
    public function __construct(public string $serverUuid) {}

    protected function call(Connection $connection): void
    {
        $connection->pauseServer($this->serverUuid);
    }
}
