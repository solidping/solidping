<?php

namespace SolidPing\Pelican\Services;

use Illuminate\Http\Client\Response;
use Illuminate\Support\Facades\Http;
use Illuminate\Support\Str;
use SensitiveParameter;
use Throwable;

/** The few calls of the SolidPing API the plugin makes. */
class SolidPingClient
{
    public function __construct(
        private readonly string $url,
        private readonly string $organization,
        #[SensitiveParameter] private readonly string $token,
    ) {}

    public static function fromConfig(): self
    {
        $settings = new Settings();
        if (!$settings->isConfigured()) {
            throw new SolidPingException(SolidPingException::NOT_CONFIGURED);
        }

        $url = (string) config('solidping.url');
        self::assertHttpUrl($url);

        return new self($url, (string) config('solidping.organization'), (string) config('solidping.token'));
    }

    public static function assertHttpUrl(string $url): void
    {
        $parts = parse_url($url);

        if (!is_array($parts) || !in_array(strtolower($parts['scheme'] ?? ''), ['http', 'https'], true)
            || blank($parts['host'] ?? null) || isset($parts['user']) || isset($parts['pass'])) {
            throw new SolidPingException(SolidPingException::INVALID_URL);
        }
    }

    /**
     * A read call that needs the admin role, and tells the failures apart.
     */
    public function testConnection(): void
    {
        try {
            $body = $this->request('GET', $this->orgPath('discovery/sources'));
        } catch (SolidPingException $exception) {
            if ($exception->reason !== SolidPingException::FORBIDDEN) {
                throw $exception;
            }

            $me = $this->request('GET', '/api/v1/auth/me');
            $slug = $me['organization']['slug'] ?? null;

            throw new SolidPingException($slug !== $this->organization
                ? SolidPingException::WRONG_ORGANIZATION
                : SolidPingException::NOT_ADMIN);
        }

        if (!array_key_exists('data', $body)) {
            throw new SolidPingException(SolidPingException::NOT_SOLIDPING);
        }
    }

    /** @return array<string, mixed>|null */
    public function findCheck(string $identifier): ?array
    {
        try {
            return $this->request('GET', $this->orgPath('checks/' . rawurlencode($identifier)));
        } catch (SolidPingException $exception) {
            if ($exception->reason === SolidPingException::NOT_FOUND) {
                return null;
            }

            throw $exception;
        }
    }

    /**
     * @param  array<string, mixed>  $body
     * @return array<string, mixed>
     */
    public function putCheck(string $slug, #[SensitiveParameter] array $body): array
    {
        return $this->request('PUT', $this->orgPath('checks/' . rawurlencode($slug)), json: $body);
    }

    /**
     * @param  array<string, mixed>  $body
     * @return array<string, mixed>
     */
    public function patchCheck(string $uid, #[SensitiveParameter] array $body): array
    {
        return $this->request('PATCH', $this->orgPath('checks/' . rawurlencode($uid)), json: $body);
    }

    public function runDiscovery(string $checkUid): void
    {
        $this->request('POST', $this->orgPath('checks/' . rawurlencode($checkUid) . '/discovery/run'));
    }

    /**
     * The checks discovery created from a group of the source check.
     *
     * @return array<int, array<string, mixed>>
     */
    public function promotedChecks(string $sourceCheckUid, string $group): array
    {
        $body = $this->request('GET', $this->orgPath('discovery/checks'), query: [
            'group' => $group,
            'sourceCheckUid' => $sourceCheckUid,
            'promoted' => 'true',
        ]);

        return $body['data'] ?? [];
    }

    private function orgPath(string $path): string
    {
        return '/api/v1/orgs/' . rawurlencode($this->organization) . '/' . $path;
    }

    /**
     * @param  array<string, string>  $query
     * @param  array<string, mixed>|null  $json
     * @return array<string, mixed>
     */
    private function request(string $method, string $path, array $query = [], #[SensitiveParameter] ?array $json = null): array
    {
        self::assertHttpUrl($this->url);

        $options = [];
        if ($query !== []) {
            $options['query'] = $query;
        }
        if ($json !== null) {
            $options['json'] = $json;
        }

        try {
            // A redirect would hand the token to another address.
            $response = Http::withToken($this->token)
                ->acceptJson()
                ->withoutRedirecting()
                ->connectTimeout(3)
                ->timeout(8)
                ->send($method, rtrim($this->url, '/') . $path, $options);
        } catch (Throwable) {
            // Not chained, whatever it is: the transport error could quote the
            // request, and its trace holds the body with the key.
            throw new SolidPingException(SolidPingException::UNREACHABLE);
        }

        if ($response->successful()) {
            $body = $response->json();
            if (!is_array($body) && $response->body() !== '') {
                throw new SolidPingException(SolidPingException::NOT_SOLIDPING);
            }

            return is_array($body) ? $body : [];
        }

        throw $this->failure($response, $json);
    }

    /** @param array<string, mixed>|null $json */
    private function failure(Response $response, #[SensitiveParameter] ?array $json): SolidPingException
    {
        if ($response->redirect()) {
            return new SolidPingException(SolidPingException::REDIRECT);
        }

        $code = $response->json('code');

        return match (true) {
            $response->status() === 401 => new SolidPingException(SolidPingException::REFUSED),
            $response->status() === 403 => new SolidPingException(SolidPingException::FORBIDDEN),
            $code === 'ORGANIZATION_NOT_FOUND' => new SolidPingException(SolidPingException::UNKNOWN_ORGANIZATION),
            $response->status() === 404 && is_string($code) => new SolidPingException(SolidPingException::NOT_FOUND),
            !is_string($code) => new SolidPingException(SolidPingException::NOT_SOLIDPING),
            default => new SolidPingException(SolidPingException::ERROR, ['detail' => $this->detail($response, $json)]),
        };
    }

    /** @param array<string, mixed>|null $json */
    private function detail(Response $response, #[SensitiveParameter] ?array $json): string
    {
        $parts = [$response->json('title'), $response->json('detail')];
        foreach ((array) $response->json('fields') as $field) {
            $parts[] = $field['message'] ?? null;
        }

        // SolidPing often repeats the title in the detail.
        $detail = implode(' ', array_unique(array_filter($parts, 'is_string')));

        $secrets = array_filter([$this->token, $json['config']['apiKey'] ?? null]);

        return Str::limit(str_replace($secrets, '***', $detail), 300);
    }
}
