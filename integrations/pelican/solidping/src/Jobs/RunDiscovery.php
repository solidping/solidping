<?php

namespace SolidPing\Pelican\Jobs;

use Illuminate\Contracts\Queue\ShouldBeUniqueUntilProcessing;
use SolidPing\Pelican\Services\Connection;

/** Asks SolidPing to list the servers now. One in the queue is enough. */
class RunDiscovery extends SolidPingJob implements ShouldBeUniqueUntilProcessing
{
    /** A lost job must not block the next ones for ever. */
    public int $uniqueFor = 600;

    protected function call(Connection $connection): void
    {
        $connection->sync();
    }
}
