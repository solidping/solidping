<?php

namespace SolidPing\Pelican\Tests;

use App\Models\ApiKey;
use Illuminate\Http\Client\Factory;
use Illuminate\Support\Facades\DB;
use Illuminate\Support\Facades\Http;
use SolidPing\Pelican\Services\Connection;
use SolidPing\Pelican\Services\SolidPingException;

class ConnectTest extends SolidPingTestCase
{
    public function test_connect_creates_one_key_and_sends_the_check(): void
    {
        $this->configure();
        $this->emptySolidping();

        (new Connection())->connect($this->admin);

        $this->assertSame(1, $this->keys());
        $key = ApiKey::query()->where('user_id', $this->admin->id)->sole();
        $this->assertSame('SolidPing', $key->memo);
        $this->assertSame(ApiKey::TYPE_ACCOUNT, $key->key_type);

        $put = $this->calls('PUT')[0];
        $this->assertSame('checks/pelican-panel', $put['path']);
        $this->assertSame('Bearer ' . self::TOKEN, $put['token']);
        $this->assertSame('pterodactyl', $put['body']['type']);
        $this->assertSame('Pelican panel', $put['body']['name']);
        $this->assertSame(1, $put['body']['regionCount']);
        $this->assertArrayNotHasKey('regions', $put['body']);
        $this->assertSame('https://panel.acme.com', $put['body']['config']['url']);
        $this->assertTrue($put['body']['config']['allServers']);
        $this->assertSame(['period' => '5m', 'autoCreate' => 'all'], $put['body']['config']['discovery']);
        // The whole key, as the panel's Client API accepts it.
        $this->assertTrue($key->is(ApiKey::findToken($put['body']['config']['apiKey'])));
        $this->assertStringStartsWith('pacc_', $put['body']['config']['apiKey']);

        $this->assertStringContainsString('SOLIDPING_CHECK_UID="chk-1"', $this->env());
        $this->assertStringContainsString('SOLIDPING_API_KEY_ID="' . $key->identifier . '"', $this->env());
        $this->assertSame('chk-1', config('solidping.check_uid'));
    }

    public function test_a_second_connect_patches_the_config_only_with_the_same_key(): void
    {
        $this->configure();
        $this->emptySolidping([
            'GET checks/chk-1' => [200, ['uid' => 'chk-1', 'config' => [
                'url' => 'https://old.acme.com',
                'maxDiskPercent' => 90,
                'discovery' => ['period' => '10m', 'autoCreate' => 'off'],
            ]]],
            'PATCH checks/chk-1' => [200, ['uid' => 'chk-1']],
        ]);

        (new Connection())->connect($this->admin);
        $key = $this->calls('PUT')[0]['body']['config']['apiKey'];
        (new Connection())->connect($this->admin);

        $this->assertSame(1, $this->keys());
        $this->assertCount(1, $this->calls('PUT'));
        $patch = $this->calls('PATCH')[0];
        $this->assertSame(['config'], array_keys($patch['body']), 'name, description and labels are left alone');
        $this->assertSame($key, $patch['body']['config']['apiKey']);
        $this->assertSame('https://panel.acme.com', $patch['body']['config']['url']);
        $this->assertSame(90, $patch['body']['config']['maxDiskPercent']);
        $this->assertSame(['period' => '10m', 'autoCreate' => 'all'], $patch['body']['config']['discovery']);
    }

    public function test_a_failed_call_leaves_no_key(): void
    {
        $this->configure();
        $this->emptySolidping([
            'PUT checks/pelican-panel' => [422, ['title' => 'Validation error', 'code' => 'VALIDATION_ERROR', 'fields' => [['message' => 'bad url']]]],
        ]);

        try {
            (new Connection())->connect($this->admin);
            $this->fail('connect should fail');
        } catch (SolidPingException $exception) {
            $this->assertStringContainsString('bad url', $exception->getMessage());
        }

        $this->assertSame(0, $this->keys());
        $this->assertEmpty(config('solidping.check_uid'));
    }

    public function test_a_failed_reconnect_keeps_the_stored_key(): void
    {
        $this->configure();
        $this->emptySolidping();
        (new Connection())->connect($this->admin);

        Http::swap(new Factory());
        $this->emptySolidping(['GET checks/chk-1' => [500, ['title' => 'boom', 'code' => 'INTERNAL_ERROR']]]);

        $this->expectException(SolidPingException::class);

        try {
            (new Connection())->connect($this->admin);
        } finally {
            $this->assertSame(1, $this->keys());
        }
    }

    public function test_a_check_the_plugin_did_not_create_is_refused(): void
    {
        $this->configure();
        $this->emptySolidping(['GET checks/pelican-panel' => [200, ['uid' => 'somebody-elses', 'config' => []]]]);

        try {
            (new Connection())->connect($this->admin);
            $this->fail('connect should refuse');
        } catch (SolidPingException $exception) {
            $this->assertSame(SolidPingException::FOREIGN_CHECK, $exception->reason);
            $this->assertStringContainsString('pelican-panel', $exception->getMessage());
        }

        $this->assertSame(0, $this->keys());
        $this->assertEmpty($this->calls('PUT'));
        $this->assertEmpty($this->calls('PATCH'));
    }

    public function test_a_key_deleted_in_the_panel_is_replaced(): void
    {
        $this->configure(['api_key_id' => 'pacc_gone000000000']);
        $this->emptySolidping();

        (new Connection())->connect($this->admin);

        $this->assertSame(1, $this->keys());
        $this->assertNotSame('pacc_gone000000000', config('solidping.api_key_id'));
    }

    public function test_an_unreadable_key_is_replaced_and_only_it_is_deleted(): void
    {
        $this->configure();
        $this->emptySolidping();
        (new Connection())->connect($this->admin);
        $first = (string) config('solidping.api_key_id');
        $other = $this->admin->createToken('mine', null)->accessToken;

        DB::table('api_keys')->where('identifier', $first)->update(['token' => 'not-encrypted']);
        config()->set('solidping.check_uid', '');
        (new Connection())->connect($this->admin);

        $this->assertNull(ApiKey::query()->where('identifier', $first)->first());
        $this->assertNotNull(ApiKey::query()->where('identifier', $other->identifier)->first());
        $this->assertSame(2, $this->keys());
    }

    public function test_the_private_location_sets_the_region_and_can_be_removed(): void
    {
        $this->configure(['private_location' => '@office']);
        $this->emptySolidping([
            'GET checks/chk-1' => [200, ['uid' => 'chk-1', 'config' => []]],
            'PATCH checks/chk-1' => [200, ['uid' => 'chk-1']],
        ]);

        (new Connection())->connect($this->admin);
        $this->assertSame(['@office'], $this->calls('PUT')[0]['body']['regions']);
        $this->assertArrayNotHasKey('regionCount', $this->calls('PUT')[0]['body']);

        config()->set('solidping.private_location', '');
        (new Connection())->connect($this->admin);
        $this->assertSame('auto', $this->calls('PATCH')[0]['body']['placement']);
        $this->assertSame(1, $this->calls('PATCH')[0]['body']['regionCount']);
        $this->assertArrayNotHasKey('regions', $this->calls('PATCH')[0]['body']);
    }

    public function test_following_off_turns_automatic_creation_off(): void
    {
        $this->configure(['follow' => false]);
        $this->emptySolidping();

        (new Connection())->connect($this->admin);

        $this->assertSame('off', $this->calls('PUT')[0]['body']['config']['discovery']['autoCreate']);
    }

    public function test_nothing_is_created_without_settings(): void
    {
        $this->solidping([]);

        try {
            (new Connection())->connect($this->admin);
            $this->fail('connect should fail');
        } catch (SolidPingException $exception) {
            $this->assertSame(SolidPingException::NOT_CONFIGURED, $exception->reason);
        }

        $this->assertSame(0, $this->keys());
    }

    public function test_sync_runs_the_discovery_of_the_check(): void
    {
        $this->connected();
        $this->solidping(['POST checks/chk-1/discovery/run' => [202, ['data' => []]]]);

        (new Connection())->sync();

        $this->assertCount(1, $this->calls('POST'));
    }

    public function test_sync_before_connect_is_refused(): void
    {
        $this->configure();
        $this->solidping([]);

        $this->expectException(SolidPingException::class);
        (new Connection())->sync();
    }
}
