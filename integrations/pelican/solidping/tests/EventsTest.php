<?php

namespace SolidPing\Pelican\Tests;

use App\Events\Server\Installed;
use App\Models\Server;
use Illuminate\Bus\Dispatcher as BusDispatcher;
use Illuminate\Contracts\Bus\Dispatcher;
use Illuminate\Support\Facades\DB;
use Illuminate\Support\Facades\Exceptions;
use Illuminate\Support\Facades\Notification;
use Illuminate\Support\Facades\Queue;
use SolidPing\Pelican\Jobs\PauseServerChecks;
use SolidPing\Pelican\Jobs\RunDiscovery;
use SolidPing\Pelican\Jobs\SolidPingJob;

class EventsTest extends SolidPingTestCase
{
    public function test_a_successful_installation_queues_one_run(): void
    {
        Queue::fake();
        $this->connected();

        event(new Installed($this->createServerModel(), true, true));
        event(new Installed($this->createServerModel(), true, true));

        Queue::assertPushed(RunDiscovery::class, 1);
    }

    public function test_a_failed_installation_queues_nothing(): void
    {
        Queue::fake();
        $this->connected();

        event(new Installed($this->createServerModel(), false, true));

        $this->assertNothingForSolidPing();
    }

    public function test_nothing_is_queued_when_following_is_off(): void
    {
        Queue::fake();
        $this->connected(['follow' => false]);
        $server = $this->createServerModel();

        event(new Installed($server, true, true));
        $server->delete();

        $this->assertNothingForSolidPing();
    }

    public function test_nothing_is_queued_when_not_connected(): void
    {
        Queue::fake();
        $this->configure();
        $server = $this->createServerModel();

        event(new Installed($server, true, true));
        $server->delete();

        $this->assertNothingForSolidPing();
    }

    private function assertNothingForSolidPing(): void
    {
        Queue::assertNotPushed(RunDiscovery::class);
        Queue::assertNotPushed(PauseServerChecks::class);
    }

    public function test_deleting_a_server_queues_its_uuid(): void
    {
        Queue::fake();
        $this->connected();
        $server = $this->createServerModel();

        $server->delete();

        Queue::assertPushed(PauseServerChecks::class, fn (PauseServerChecks $job) => $job->serverUuid === $server->uuid);
    }

    public function test_the_run_calls_solidping(): void
    {
        $this->connected();
        $this->solidping(['POST checks/chk-1/discovery/run' => [202, ['data' => []]]]);

        event(new Installed($this->createServerModel(), true, true));

        $this->assertCount(1, $this->calls('POST'));
    }

    public function test_a_queued_job_does_nothing_once_following_is_off(): void
    {
        $this->connected(['follow' => false]);
        $this->solidping([]);

        (new RunDiscovery())->handle();

        $this->assertEmpty($this->calls);
    }

    public function test_deleting_a_server_disables_only_the_checks_of_its_group_and_source(): void
    {
        $this->connected();
        $server = $this->createServerModel();
        $this->solidping([
            'GET discovery/checks' => [200, ['data' => [
                ['sourceCheckUid' => 'chk-1', 'promotedToCheckUid' => 'state'],
                ['sourceCheckUid' => 'chk-1', 'promotedToCheckUid' => 'game'],
                ['sourceCheckUid' => 'chk-1', 'promotedToCheckUid' => 'already-gone'],
                ['sourceCheckUid' => 'other', 'promotedToCheckUid' => 'foreign'],
                ['sourceCheckUid' => 'chk-1'],
            ]]],
            'PATCH checks/state' => [200, ['uid' => 'state']],
            'PATCH checks/game' => [200, ['uid' => 'game']],
        ]);

        $server->delete();

        $this->assertNull(Server::query()->find($server->id));
        $query = $this->calls('GET')[0]['query'];
        $this->assertSame(['group' => 'uuid:' . $server->uuid, 'sourceCheckUid' => 'chk-1', 'promoted' => 'true'], $query);
        $patched = $this->calls('PATCH');
        $this->assertSame(['checks/state', 'checks/game', 'checks/already-gone'], array_column($patched, 'path'));
        $this->assertSame([['enabled' => false]], array_values(array_unique(array_column($patched, 'body'), SORT_REGULAR)));
    }

    public function test_an_unreachable_solidping_does_not_block_a_deletion_and_the_job_retries(): void
    {
        Exceptions::fake();
        $this->connected();
        $server = $this->createServerModel();
        $this->solidping(['GET discovery/checks' => 'unreachable']);

        $server->delete();

        $this->assertNull(Server::query()->find($server->id));

        $job = (new PauseServerChecks($server->uuid))->withFakeQueueInteractions();
        $job->handle();
        $job->assertReleased($job->retryDelay);
    }

    public function test_an_unreachable_solidping_does_not_fail_an_installation(): void
    {
        Exceptions::fake();
        $this->connected();
        $this->solidping(['POST checks/chk-1/discovery/run' => 'unreachable']);

        event(new Installed($this->createServerModel(), true, true));

        $this->assertCount(1, $this->calls('POST'));
    }

    public function test_the_last_attempt_is_not_released(): void
    {
        Exceptions::fake();
        $this->connected();
        $this->solidping(['POST checks/chk-1/discovery/run' => 'unreachable']);

        $job = (new RunDiscovery())->withFakeQueueInteractions();
        $job->tries = 1;
        $job->handle();

        $job->assertNotReleased();
    }

    public function test_nothing_is_queued_by_a_rolled_back_deletion(): void
    {
        Queue::fake();
        $this->connected();
        $server = $this->createServerModel();

        DB::beginTransaction();
        $server->delete();
        DB::rollBack();

        $this->assertNothingForSolidPing();
    }

    public function test_a_broken_queue_fails_neither_a_deletion_nor_an_installation_in_a_transaction(): void
    {
        Exceptions::fake();
        // The panel's own "installed" notification is queued too.
        Notification::fake();
        $this->connected();
        $server = $this->createServerModel();
        $other = $this->createServerModel();
        // A queue that fails on push, so at the commit for a job sent after it.
        // For our two jobs only: the panel's own listeners keep their queue.
        config()->set('queue.connections.broken', ['driver' => 'database', 'table' => 'no_such_table', 'queue' => 'default']);
        $queues = fn (?string $connection = null) => app('queue')->connection($connection);
        $this->app->instance(Dispatcher::class, new class($this->app, $queues) extends BusDispatcher
        {
            public function dispatch($command)
            {
                if ($command instanceof SolidPingJob) {
                    $command->onConnection('broken');
                }

                return parent::dispatch($command);
            }
        });

        DB::transaction(function () use ($server, $other) {
            $server->delete();
            event(new Installed($other, true, true));
        });

        $this->assertNull(Server::query()->find($server->id));
        Exceptions::assertReportedCount(2);
    }
}
