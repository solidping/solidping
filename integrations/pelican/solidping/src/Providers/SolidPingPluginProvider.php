<?php

namespace SolidPing\Pelican\Providers;

use App\Events\Server\Installed;
use App\Models\Server;
use Closure;
use Illuminate\Support\Facades\DB;
use Illuminate\Support\Facades\Event;
use Illuminate\Support\ServiceProvider;
use SolidPing\Pelican\Jobs\PauseServerChecks;
use SolidPing\Pelican\Jobs\RunDiscovery;
use SolidPing\Pelican\Services\Settings;
use Throwable;

class SolidPingPluginProvider extends ServiceProvider
{
    public function boot(): void
    {
        Event::listen(Installed::class, function (Installed $event) {
            if ($event->successful) {
                $this->follow(fn () => RunDiscovery::dispatch());
            }
        });

        Server::deleted(function (Server $server) {
            $uuid = $server->uuid;

            $this->follow(fn () => PauseServerChecks::dispatch($uuid));
        });
    }

    /**
     * Queues once the running transaction is committed. An installation or a
     * deletion never fails because of SolidPing, so the try is inside the
     * callback: the queue is only reached at the commit.
     */
    private function follow(Closure $dispatch): void
    {
        DB::afterCommit(function () use ($dispatch) {
            try {
                if ((new Settings())->follows()) {
                    // The pending dispatch is sent when it is destroyed, inside this try.
                    $dispatch();
                }
            } catch (Throwable $exception) {
                report($exception);
            }
        });
    }
}
