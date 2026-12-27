<?php

namespace SolidPing\Pelican\Tests;

use PHPUnit\Framework\Attributes\DataProvider;
use SolidPing\Pelican\Services\Connection;
use SolidPing\Pelican\Services\SolidPingClient;
use SolidPing\Pelican\Services\SolidPingException;

class TestConnectionTest extends SolidPingTestCase
{
    /** @return array<string, array{mixed, mixed, string}> */
    public static function failures(): array
    {
        $forbidden = [403, ['title' => 'Forbidden', 'code' => 'FORBIDDEN']];

        return [
            'unreachable' => ['unreachable', null, 'unreachable'],
            'redirect' => [[301, [], ['Location' => 'https://elsewhere.acme.com']], null, 'redirect'],
            'not SolidPing' => [[200, '<html></html>'], null, 'not_solidping'],
            'not SolidPing, 404' => [[404, 'nope'], null, 'not_solidping'],
            'token refused' => [[401, ['title' => 'Invalid token', 'code' => 'INVALID_TOKEN']], null, 'refused'],
            'unknown organization' => [[404, ['title' => 'Organization not found', 'code' => 'ORGANIZATION_NOT_FOUND']], null, 'unknown_organization'],
            'no admin role' => [$forbidden, [200, ['organization' => ['slug' => 'acme']]], 'not_admin'],
            'token of another organization' => [$forbidden, [200, ['organization' => ['slug' => 'other']]], 'wrong_organization'],
        ];
    }

    #[DataProvider('failures')]
    public function test_each_failure_has_its_own_message(mixed $sources, mixed $me, string $reason): void
    {
        $this->configure();
        $this->solidping(array_filter([
            'GET discovery/sources' => $sources,
            'GET /api/v1/auth/me' => $me,
        ]));

        try {
            (new Connection())->test();
            $this->fail('the test should fail');
        } catch (SolidPingException $exception) {
            $this->assertSame($reason, $exception->reason);
            $this->assertSame(trans("solidping::strings.errors.$reason"), $exception->getMessage());
        }

        $this->assertEmpty($this->calls('PUT'));
    }

    public function test_the_messages_differ(): void
    {
        $messages = array_map(fn ($reason) => trans("solidping::strings.errors.$reason"), ['unreachable', 'refused', 'unknown_organization', 'not_admin']);

        $this->assertCount(4, array_unique($messages));
    }

    public function test_a_working_connection_passes(): void
    {
        $this->configure();
        $this->emptySolidping();

        (new Connection())->test();

        $this->assertCount(1, $this->calls('GET'));
    }

    #[DataProvider('badUrls')]
    public function test_only_http_addresses_are_called(string $url): void
    {
        $this->configure(['url' => $url]);
        $this->solidping([]);

        $this->expectException(SolidPingException::class);

        try {
            (new Connection())->test();
        } finally {
            $this->assertEmpty($this->calls);
        }
    }

    /** @return array<string, array{string}> */
    public static function badUrls(): array
    {
        return [
            'ftp' => ['ftp://solidping.acme.com'],
            'file' => ['file:///etc/passwd'],
            'no scheme' => ['solidping.acme.com'],
            'credentials' => ['https://user:pass@solidping.acme.com'],
            'no host' => ['https://'],
        ];
    }

    public function test_the_secrets_the_server_echoes_are_removed(): void
    {
        $this->solidping(['PUT checks/x' => fn () => [422, ['title' => 'bad ' . self::TOKEN . ' pacc_key', 'detail' => 'bad ' . self::TOKEN . ' pacc_key', 'code' => 'VALIDATION_ERROR']]]);
        $client = new SolidPingClient(self::BASE, 'acme', self::TOKEN);

        try {
            $client->putCheck('x', ['config' => ['apiKey' => 'pacc_key']]);
            $this->fail('should fail');
        } catch (SolidPingException $exception) {
            $this->assertStringNotContainsString(self::TOKEN, $exception->getMessage());
            $this->assertStringNotContainsString('pacc_key', $exception->getMessage());
            $this->assertStringContainsString('bad ***', $exception->getMessage());
            $this->assertSame(1, substr_count($exception->getMessage(), 'bad ***'), 'said once');
        }
    }
}
