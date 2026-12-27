<?php

namespace SolidPing\Pelican\Jobs;

use Illuminate\Bus\Queueable;
use Illuminate\Contracts\Queue\ShouldQueue;
use Illuminate\Foundation\Bus\Dispatchable;
use Illuminate\Queue\InteractsWithQueue;
use SolidPing\Pelican\Services\Connection;
use SolidPing\Pelican\Services\Settings;
use Throwable;

/** A call to SolidPing: retried, reported, never thrown to the panel. */
abstract class SolidPingJob implements ShouldQueue
{
    use Dispatchable;
    use InteractsWithQueue;
    use Queueable;

    public int $tries = 4;

    public int $timeout = 30;

    public int $retryDelay = 60;

    abstract protected function call(Connection $connection): void;

    public function handle(): void
    {
        // Disconnected or switched off since it was queued.
        if (!(new Settings())->follows()) {
            return;
        }

        try {
            $this->call(new Connection());
        } catch (Throwable $exception) {
            report($exception);

            if ($this->attempts() < $this->tries) {
                $this->release($this->retryDelay);
            }
        }
    }
}
