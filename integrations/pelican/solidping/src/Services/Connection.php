<?php

namespace SolidPing\Pelican\Services;

use App\Facades\Activity;
use App\Models\ApiKey;
use App\Models\User;
use Illuminate\Contracts\Encryption\DecryptException;
use SensitiveParameter;
use Throwable;

/** What the plugin does with the check of this panel in SolidPing. */
class Connection
{
    private const KEY_MEMO = 'SolidPing';

    private const CHECK_NAME = 'Pelican panel';

    private const PERIOD = '5m';

    public function __construct(private readonly Settings $settings = new Settings()) {}

    public function test(): void
    {
        SolidPingClient::fromConfig()->testConnection();
    }

    /**
     * Creates or updates the check of the panel with a Client API key of
     * $user. A key the plugin created earlier is used again.
     */
    public function connect(User $user): void
    {
        $client = SolidPingClient::fromConfig();
        // Before any key exists: what cannot be stored must not be created.
        $this->settings->assertWritable();
        $client->testConnection();

        $previous = $this->pluginKey();
        $plain = $previous ? $this->plainKey($previous) : null;
        $created = null;

        if ($plain === null) {
            $token = $user->createToken(self::KEY_MEMO, null);
            $created = $token->accessToken;
            // plainTextToken is only the secret half: the key starts with its identifier.
            $plain = $created->identifier . $token->plainTextToken;

            Activity::event('user:api-key.create')
                ->actor($user)
                ->subject($user)
                ->subject($created)
                ->property('identifier', $created->identifier)
                ->log();
        }

        try {
            $uid = $this->upsertCheck($client, $plain);

            $this->settings->write([
                'check_uid' => $uid,
                'api_key_id' => $created->identifier ?? $previous->identifier,
                'applied_location' => (string) config('solidping.private_location'),
            ]);
        } catch (Throwable $exception) {
            if ($created) {
                $this->deleteKey($created, $user);
            }

            throw $exception;
        }

        // Only the key this plugin created before, never another one.
        if ($created && $previous) {
            $this->deleteKey($previous, $user);
        }
    }

    public function sync(): void
    {
        $this->assertConnected();

        SolidPingClient::fromConfig()->runDiscovery((string) config('solidping.check_uid'));
    }

    /** Disables the checks of a server that no longer exists. */
    public function pauseServer(string $serverUuid): void
    {
        $this->assertConnected();

        $client = SolidPingClient::fromConfig();
        $source = (string) config('solidping.check_uid');

        foreach ($client->promotedChecks($source, 'uuid:' . $serverUuid) as $row) {
            $uid = $row['promotedToCheckUid'] ?? null;
            if (!is_string($uid) || ($row['sourceCheckUid'] ?? null) !== $source) {
                continue;
            }

            try {
                $client->patchCheck($uid, ['enabled' => false]);
            } catch (SolidPingException $exception) {
                if ($exception->reason !== SolidPingException::NOT_FOUND) {
                    throw $exception;
                }
            }
        }
    }

    public function checkUrl(): ?string
    {
        if (!$this->settings->isConnected()) {
            return null;
        }

        return rtrim((string) config('solidping.url'), '/') . '/d/orgs/'
            . rawurlencode((string) config('solidping.organization')) . '/checks/'
            . rawurlencode((string) config('solidping.check_uid'));
    }

    private function assertConnected(): void
    {
        if (!$this->settings->isConnected()) {
            throw new SolidPingException(SolidPingException::NOT_CONNECTED);
        }
    }

    private function upsertCheck(SolidPingClient $client, #[SensitiveParameter] string $key): string
    {
        $config = [
            'url' => rtrim((string) config('app.url'), '/'),
            'apiKey' => $key,
            'allServers' => true,
        ];
        $autoCreate = config('solidping.follow') ? 'all' : 'off';
        $location = (string) config('solidping.private_location');
        $uid = (string) config('solidping.check_uid');

        $check = $uid !== '' ? $client->findCheck($uid) : null;

        if ($check !== null) {
            // PATCH, not PUT: PUT would overwrite the name, the description and
            // the labels a person set. The config is replaced as a whole, so
            // what a person added to it is carried over.
            $existing = (array) ($check['config'] ?? []);
            unset($existing['server']);
            $discovery = array_merge(['period' => self::PERIOD], (array) ($existing['discovery'] ?? []), ['autoCreate' => $autoCreate]);

            $body = ['config' => array_merge($existing, $config, ['discovery' => $discovery])];
            if ($location !== '') {
                $body['regions'] = [$location];
            } elseif (config('solidping.applied_location')) {
                // Back to a default placement, in one region as creating checks needs.
                $body['placement'] = 'auto';
                $body['regionCount'] = 1;
            }

            $client->patchCheck((string) $check['uid'], $body);

            return (string) $check['uid'];
        }

        $slug = (string) config('solidping.check_slug');
        if ($client->findCheck($slug) !== null) {
            throw new SolidPingException(SolidPingException::FOREIGN_CHECK, ['slug' => $slug]);
        }

        $body = [
            'name' => self::CHECK_NAME,
            'type' => 'pterodactyl',
            'config' => $config + ['discovery' => ['period' => self::PERIOD, 'autoCreate' => $autoCreate]],
        ];
        // Creating checks from listings needs a check that runs in one region.
        if ($location !== '') {
            $body['regions'] = [$location];
        } else {
            $body['regionCount'] = 1;
        }

        return (string) $client->putCheck($slug, $body)['uid'];
    }

    private function pluginKey(): ?ApiKey
    {
        $identifier = (string) config('solidping.api_key_id');

        return $identifier === '' ? null : ApiKey::query()
            ->where('identifier', $identifier)
            ->where('key_type', ApiKey::TYPE_ACCOUNT)
            ->first();
    }

    private function plainKey(ApiKey $key): ?string
    {
        if ($key->expires_at?->isPast()) {
            return null;
        }

        try {
            return $key->identifier . $key->token;
        } catch (DecryptException) {
            return null;
        }
    }

    private function deleteKey(ApiKey $key, User $actor): void
    {
        $key->delete();

        Activity::event('user:api-key.delete')
            ->actor($actor)
            ->subject($actor)
            ->property('identifier', $key->identifier)
            ->log();
    }
}
