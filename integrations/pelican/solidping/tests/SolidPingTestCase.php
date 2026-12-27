<?php

namespace SolidPing\Pelican\Tests;

use App\Models\ApiKey;
use App\Models\Role;
use App\Models\User;
use App\Tests\Integration\IntegrationTestCase;
use Illuminate\Http\Client\ConnectionException;
use Illuminate\Http\Client\Request;
use Illuminate\Support\Facades\File;
use Illuminate\Support\Facades\Http;
use SolidPing\Pelican\Providers\SolidPingPluginProvider;

abstract class SolidPingTestCase extends IntegrationTestCase
{
    protected const TOKEN = 'pat_super_secret_token';

    protected const BASE = 'https://solidping.acme.com';

    protected string $environmentDirectory;

    protected User $admin;

    /** @var array<int, array{method: string, path: string, query: array<mixed>, body: array<mixed>, token: string}> */
    protected array $calls = [];

    protected function setUp(): void
    {
        parent::setUp();

        // The plugin writes its settings to the .env file: give it a throwaway one.
        $this->environmentDirectory = sys_get_temp_dir() . '/solidping-' . uniqid();
        File::makeDirectory($this->environmentDirectory);
        File::put($this->environmentDirectory . '/.env', '');
        $this->app->useEnvironmentPath($this->environmentDirectory);

        config()->set('solidping', require plugin_path('solidping', 'config', 'solidping.php'));
        app('translator')->addNamespace('solidping', plugin_path('solidping', 'lang'));
        config()->set('app.url', 'https://panel.acme.com');
        config()->set('panel.api.key_limit', null);

        $this->app->register(SolidPingPluginProvider::class);

        Http::preventStrayRequests();

        $this->admin = User::factory()->create();
        $this->admin->syncRoles(Role::getRootAdmin());
    }

    protected function tearDown(): void
    {
        File::deleteDirectory($this->environmentDirectory);

        parent::tearDown();
    }

    protected function configure(array $overrides = []): void
    {
        foreach (array_merge([
            'url' => self::BASE,
            'organization' => 'acme',
            'token' => self::TOKEN,
        ], $overrides) as $key => $value) {
            config()->set("solidping.$key", $value);
        }
    }

    protected function connected(array $overrides = []): void
    {
        $this->configure(array_merge(['check_uid' => 'chk-1'], $overrides));
    }

    /**
     * Fakes SolidPing. Each route is "METHOD path", path relative to the
     * organization (or starting with /); the value is [status, body], a
     * closure returning it, or "unreachable".
     *
     * @param  array<string, mixed>  $routes
     */
    protected function solidping(array $routes): void
    {
        Http::fake(function (Request $request) use ($routes) {
            $parts = parse_url($request->url());
            parse_str($parts['query'] ?? '', $query);
            $path = str_replace('/api/v1/orgs/acme/', '', $parts['path']);

            $this->calls[] = [
                'method' => $request->method(),
                'path' => $path,
                'query' => $query,
                'body' => $request->data(),
                'token' => $request->header('Authorization')[0] ?? '',
            ];

            $route = $routes[$request->method() . ' ' . $path] ?? [404, ['title' => 'Check not found', 'code' => 'CHECK_NOT_FOUND']];
            if ($route === 'unreachable') {
                throw new ConnectionException('cURL error 7: connection refused');
            }
            if ($route instanceof \Closure) {
                $route = $route($request);
            }

            return Http::response($route[1], $route[0], $route[2] ?? []);
        });
    }

    /** The routes of a SolidPing where the panel has no check yet. */
    protected function emptySolidping(array $overrides = []): void
    {
        $this->solidping(array_merge([
            'GET discovery/sources' => [200, ['data' => []]],
            'PUT checks/pelican-panel' => [201, ['uid' => 'chk-1']],
        ], $overrides));
    }

    /** @return array<int, array<string, mixed>> */
    protected function calls(string $method): array
    {
        return array_values(array_filter($this->calls, fn (array $call) => $call['method'] === $method));
    }

    protected function keys(): int
    {
        return ApiKey::query()->where('user_id', $this->admin->id)->count();
    }

    protected function env(): string
    {
        return File::get($this->environmentDirectory . '/.env');
    }
}
