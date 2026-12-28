<?php

namespace SolidPing\Pelican\Filament\Admin\Pages;

use App\Enums\TablerIcon;
use BackedEnum;
use Closure;
use Filament\Actions\Action;
use Filament\Infolists\Components\TextEntry;
use Filament\Notifications\Notification;
use Filament\Pages\Page;
use Filament\Schemas\Components\Section;
use Filament\Schemas\Schema;
use SolidPing\Pelican\Services\Connection;
use SolidPing\Pelican\Services\Settings;
use Throwable;

class SolidPing extends Page
{
    protected static string|BackedEnum|null $navigationIcon = TablerIcon::Heart;

    public static function canAccess(): bool
    {
        return user()?->isRootAdmin() ?? false;
    }

    public function getTitle(): string
    {
        return trans('solidping::strings.title');
    }

    public static function getNavigationLabel(): string
    {
        return trans('solidping::strings.title');
    }

    public static function getNavigationGroup(): ?string
    {
        return trans('admin/dashboard.advanced');
    }

    public function content(Schema $schema): Schema
    {
        $settings = new Settings();

        return $schema->components([
            Section::make(trans('solidping::strings.page.state'))->schema([
                TextEntry::make('state')
                    ->hiddenLabel()
                    ->badge()
                    ->color($settings->isConnected() ? 'success' : 'gray')
                    ->state(trans('solidping::strings.page.' . ($settings->isConnected() ? 'connected' : 'not_connected')))
                    ->extraAttributes(['data-testid' => 'solidping-state']),
                TextEntry::make('check')
                    ->label(trans('solidping::strings.page.check'))
                    ->state(trans('solidping::strings.page.open'))
                    ->url((new Connection())->checkUrl(), shouldOpenInNewTab: true)
                    ->color('primary')
                    ->visible($settings->isConnected())
                    ->extraAttributes(['data-testid' => 'solidping-check-link']),
                TextEntry::make('setup')
                    ->hiddenLabel()
                    ->state(trans('solidping::strings.page.not_configured'))
                    ->visible(!$settings->isConfigured()),
                TextEntry::make('before')
                    ->hiddenLabel()
                    ->state(trans('solidping::strings.page.before_connect', ['panel' => config('app.url')]))
                    ->extraAttributes(['data-testid' => 'solidping-before-connect']),
                TextEntry::make('private')
                    ->hiddenLabel()
                    ->state(trans('solidping::strings.page.private_note'))
                    ->visible(filled(config('solidping.private_location'))),
            ]),
        ]);
    }

    protected function getHeaderActions(): array
    {
        // ->button(): the panel turns actions into icon buttons, which would be blank here.
        return [
            Action::make('test')
                ->button()
                ->label(trans('solidping::strings.actions.test'))
                ->color('gray')
                ->extraAttributes(['data-testid' => 'solidping-test'])
                ->action(fn () => $this->attempt(
                    fn (Connection $connection) => $connection->test(),
                    'test_ok',
                )),
            Action::make('connect')
                ->button()
                ->label(trans('solidping::strings.actions.connect'))
                ->requiresConfirmation()
                ->modalDescription(fn () => trans('solidping::strings.page.before_connect', ['panel' => config('app.url')]))
                ->extraAttributes(['data-testid' => 'solidping-connect'])
                ->action(fn () => $this->attempt(
                    fn (Connection $connection) => $connection->connect(user()),
                    'connected',
                )),
            Action::make('sync')
                ->button()
                ->label(trans('solidping::strings.actions.sync'))
                ->color('gray')
                ->disabled(fn () => !(new Settings())->isConnected())
                ->extraAttributes(['data-testid' => 'solidping-sync'])
                ->action(fn () => $this->attempt(
                    fn (Connection $connection) => $connection->sync(),
                    'synced',
                )),
        ];
    }

    private function attempt(Closure $call, string $success): void
    {
        abort_unless(static::canAccess(), 403);

        try {
            $call(new Connection());

            Notification::make()->success()->title(trans("solidping::strings.notifications.$success"))->send();
        } catch (Throwable $exception) {
            report($exception);

            Notification::make()
                ->danger()
                ->title(trans('solidping::strings.notifications.failed'))
                ->body($exception->getMessage())
                ->send();
        }
    }
}
