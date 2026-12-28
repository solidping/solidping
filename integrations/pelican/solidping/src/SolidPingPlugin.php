<?php

namespace SolidPing\Pelican;

use App\Contracts\Plugins\HasPluginSettings;
use Error;
use Exception;
use Filament\Contracts\Plugin;
use Filament\Forms\Components\TextInput;
use Filament\Forms\Components\Toggle;
use Filament\Notifications\Notification;
use Filament\Panel;
use ReflectionProperty;
use SensitiveParameter;
use SolidPing\Pelican\Filament\Admin\Pages\SolidPing;
use SolidPing\Pelican\Services\Settings;
use SolidPing\Pelican\Services\SolidPingClient;
use Throwable;

class SolidPingPlugin implements HasPluginSettings, Plugin
{
    public function getId(): string
    {
        return 'solidping';
    }

    public function register(Panel $panel): void
    {
        $panel->pages([SolidPing::class]);
    }

    public function boot(Panel $panel): void {}

    /** @return array<string, mixed> */
    public function getSettingsFormData(): array
    {
        // The token is deliberately absent: it is never filled back.
        return [
            'SOLIDPING_URL' => config('solidping.url'),
            'SOLIDPING_ORGANIZATION' => config('solidping.organization'),
            'SOLIDPING_FOLLOW' => (bool) config('solidping.follow'),
            'SOLIDPING_PRIVATE_LOCATION' => config('solidping.private_location'),
        ];
    }

    public function getSettingsForm(): array
    {
        return [
            TextInput::make('SOLIDPING_URL')
                ->label(trans('solidping::strings.settings.url'))
                ->helperText(trans('solidping::strings.settings.url_help'))
                ->required()
                ->url()
                ->startsWith(['http://', 'https://'])
                ->extraInputAttributes(['data-testid' => 'solidping-url']),
            TextInput::make('SOLIDPING_ORGANIZATION')
                ->label(trans('solidping::strings.settings.organization'))
                ->required()
                ->regex('/^[a-z0-9][a-z0-9-]*$/')
                ->extraInputAttributes(['data-testid' => 'solidping-organization']),
            TextInput::make('SOLIDPING_TOKEN')
                ->label(trans('solidping::strings.settings.token'))
                ->helperText(trans('solidping::strings.settings.token_help'))
                ->password()
                ->autocomplete('new-password')
                ->extraInputAttributes(['data-testid' => 'solidping-token']),
            Toggle::make('SOLIDPING_FOLLOW')
                ->label(trans('solidping::strings.settings.follow'))
                ->helperText(trans('solidping::strings.settings.follow_help'))
                ->inline(false),
            TextInput::make('SOLIDPING_PRIVATE_LOCATION')
                ->label(trans('solidping::strings.settings.private_location'))
                ->helperText(trans('solidping::strings.settings.private_location_help'))
                ->placeholder('@office')
                ->regex('/^@?[a-z0-9][a-z0-9\/-]*$/')
                ->extraInputAttributes(['data-testid' => 'solidping-private-location']),
        ];
    }

    /** @param array<mixed, mixed> $data */
    public function saveSettings(#[SensitiveParameter] array $data): void
    {
        // The panel swallows what saveSettings throws, so every failure is told here.
        try {
            $settings = new Settings();
            $url = rtrim(trim((string) ($data['SOLIDPING_URL'] ?? '')), '/');
            SolidPingClient::assertHttpUrl($url);

            $organization = trim((string) ($data['SOLIDPING_ORGANIZATION'] ?? ''));
            $location = trim((string) ($data['SOLIDPING_PRIVATE_LOCATION'] ?? ''));
            if ($location !== '' && !str_starts_with($location, '@')) {
                $location = '@' . $location;
            }
            $follow = (bool) ($data['SOLIDPING_FOLLOW'] ?? false);

            $moved = $url !== config('solidping.url') || $organization !== config('solidping.organization');
            $changed = $follow !== (bool) config('solidping.follow') || $location !== config('solidping.private_location');
            $wasConnected = $settings->isConnected();

            $values = [
                'url' => $url,
                'organization' => $organization,
                'follow' => $follow,
                'private_location' => $location,
            ];

            $token = trim((string) ($data['SOLIDPING_TOKEN'] ?? ''));
            if ($token !== '') {
                $values['token'] = $token;
            }

            // The stored check belongs to the previous server or organization.
            if ($moved) {
                $values['check_uid'] = '';
                $values['applied_location'] = '';
            }

            $settings->write($values);

            Notification::make()
                ->success()
                ->title(trans('solidping::strings.settings.saved'))
                ->body($wasConnected && ($moved || $changed) ? trans('solidping::strings.settings.reconnect') : null)
                ->send();
        } catch (Throwable $exception) {
            $this->forgetArguments($exception);
            report($exception);

            Notification::make()
                ->danger()
                ->title(trans('solidping::strings.settings.not_saved'))
                ->body($exception->getMessage())
                ->send();
        }
    }

    /**
     * The panel's own frames above and below saveSettings receive the token
     * too, and cannot be marked sensitive: the report keeps no argument.
     */
    private function forgetArguments(Throwable $exception): void
    {
        for ($current = $exception; $current !== null; $current = $current->getPrevious()) {
            $trace = new ReflectionProperty($current instanceof Error ? Error::class : Exception::class, 'trace');
            $trace->setValue($current, array_map(
                fn (array $frame) => array_diff_key($frame, ['args' => true]),
                $current->getTrace(),
            ));
        }
    }
}
