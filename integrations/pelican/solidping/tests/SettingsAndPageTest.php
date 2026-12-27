<?php

namespace SolidPing\Pelican\Tests;

use App\Models\Role;
use App\Models\User;
use Filament\Actions\Action;
use Filament\Facades\Filament;
use Filament\Notifications\Livewire\Notifications;
use Filament\Notifications\NotificationMailbox;
use Illuminate\Log\Events\MessageLogged;
use Illuminate\Support\Facades\Event;
use Illuminate\Support\Facades\Exceptions;
use Livewire\Livewire;
use SolidPing\Pelican\Filament\Admin\Pages\SolidPing;
use SolidPing\Pelican\Services\SolidPingException;
use SolidPing\Pelican\SolidPingPlugin;

class SettingsAndPageTest extends SolidPingTestCase
{
    protected function setUp(): void
    {
        parent::setUp();

        Filament::setCurrentPanel(Filament::getPanel('admin'));
    }

    protected function tearDown(): void
    {
        Filament::setCurrentPanel(null);

        parent::tearDown();
    }

    /** @return array<string, mixed> */
    private function form(array $overrides = []): array
    {
        return array_merge([
            'SOLIDPING_URL' => self::BASE . '/',
            'SOLIDPING_ORGANIZATION' => 'acme',
            'SOLIDPING_TOKEN' => '',
            'SOLIDPING_FOLLOW' => true,
            'SOLIDPING_PRIVATE_LOCATION' => '',
        ], $overrides);
    }

    /** Every notification sent since the last call. */
    private function notifications(): string
    {
        app(NotificationMailbox::class)->flush();
        $component = new Notifications();
        $component->mount();
        $component->pullNotifications();

        return json_encode($component->notifications->map->toArray()->values(), JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE);
    }

    public function test_the_form_data_never_holds_the_token(): void
    {
        $this->configure();

        $data = (new SolidPingPlugin())->getSettingsFormData();

        $this->assertArrayNotHasKey('SOLIDPING_TOKEN', $data);
        $this->assertStringNotContainsString(self::TOKEN, json_encode($data));
        $this->assertCount(5, (new SolidPingPlugin())->getSettingsForm());
    }

    public function test_an_empty_token_keeps_the_stored_one(): void
    {
        (new SolidPingPlugin())->saveSettings($this->form(['SOLIDPING_TOKEN' => self::TOKEN]));
        (new SolidPingPlugin())->saveSettings($this->form(['SOLIDPING_PRIVATE_LOCATION' => 'office', 'SOLIDPING_FOLLOW' => false]));

        $this->assertSame(self::TOKEN, config('solidping.token'));
        $this->assertStringContainsString('SOLIDPING_TOKEN="' . self::TOKEN . '"', $this->env());
        $this->assertSame(self::BASE, config('solidping.url'));
        $this->assertSame('@office', config('solidping.private_location'));
        $this->assertFalse(config('solidping.follow'));
        $this->assertStringContainsString('SOLIDPING_FOLLOW=false', $this->env());
        $this->assertStringNotContainsString(self::TOKEN, $this->notifications());
    }

    public function test_moving_to_another_server_forgets_the_check(): void
    {
        $this->connected();

        (new SolidPingPlugin())->saveSettings($this->form(['SOLIDPING_URL' => 'https://other.acme.com']));

        $this->assertSame('', config('solidping.check_uid'));
        $this->assertStringContainsString(trans('solidping::strings.settings.reconnect'), $this->notifications());
    }

    public function test_a_wrong_url_is_refused_and_told(): void
    {
        Exceptions::fake();

        (new SolidPingPlugin())->saveSettings($this->form(['SOLIDPING_URL' => 'ftp://solidping.acme.com']));

        $this->assertStringNotContainsString('SOLIDPING_URL', $this->env());
        $this->assertStringContainsString(trans('solidping::strings.settings.not_saved'), $this->notifications());
    }

    public function test_a_read_only_env_file_is_told(): void
    {
        Exceptions::fake();
        config()->set('panel.env_read_only', true);

        (new SolidPingPlugin())->saveSettings($this->form());

        $this->assertStringContainsString(trans('solidping::strings.settings.read_only'), $this->notifications());
    }

    public function test_no_secret_in_the_logs_reports_or_notifications(): void
    {
        Exceptions::fake();
        $logged = [];
        Event::listen(MessageLogged::class, function (MessageLogged $event) use (&$logged) {
            $logged[] = $event->message . json_encode($event->context);
        });
        $this->configure();
        $this->emptySolidping([
            'PUT checks/pelican-panel' => fn ($request) => [422, ['code' => 'VALIDATION_ERROR', 'title' => 'refused ' . $request['config']['apiKey'] . ' ' . self::TOKEN]],
        ]);
        $this->actingAs($this->admin);

        Livewire::test(SolidPing::class)->callAction('connect');

        $key = $this->calls('PUT')[0]['body']['config']['apiKey'];
        $reported = [];
        Exceptions::assertReported(function (SolidPingException $exception) use (&$reported) {
            $reported[] = (string) $exception;

            return true;
        });
        $everything = implode("\n", [...$logged, ...$reported, $this->notifications()]);
        $this->assertStringContainsString(trans('solidping::strings.notifications.failed'), $everything);
        $this->assertStringNotContainsString(self::TOKEN, $everything);
        $this->assertStringNotContainsString($key, $everything);
        $this->assertStringNotContainsString(substr($key, 16), $everything);
    }

    public function test_only_a_root_administrator_can_open_the_page(): void
    {
        $user = User::factory()->create();
        $this->actingAs($user);
        $this->assertFalse(SolidPing::canAccess());
        Livewire::test(SolidPing::class)->assertForbidden();

        $role = Role::findOrCreate('Helper', Role::DEFAULT_GUARD_NAME);
        $user->syncRoles($role);
        $this->assertFalse(SolidPing::canAccess());
        Livewire::test(SolidPing::class)->assertForbidden();

        $this->actingAs($this->admin);
        $this->assertTrue(SolidPing::canAccess());
    }

    public function test_the_page_says_what_connect_does_and_runs_its_actions(): void
    {
        $this->configure();
        $this->emptySolidping();
        $this->actingAs($this->admin);

        $page = Livewire::test(SolidPing::class)
            ->assertSee(trans('solidping::strings.page.not_connected'))
            ->assertSee('https://panel.acme.com')
            ->assertActionDisabled('sync')
            // The panel makes actions icon buttons by default: without an icon they are blank.
            ->assertActionExists('test', fn (Action $action) => !$action->isIconButton())
            ->assertActionExists('connect', fn (Action $action) => !$action->isIconButton())
            ->assertActionExists('sync', fn (Action $action) => !$action->isIconButton())
            ->callAction('test');
        $this->assertStringContainsString(trans('solidping::strings.notifications.test_ok'), $this->notifications());

        $page->callAction('connect');
        $this->assertSame('chk-1', config('solidping.check_uid'));

        Livewire::test(SolidPing::class)
            ->assertSee(trans('solidping::strings.page.connected'))
            ->assertSeeHtml(self::BASE . '/d/orgs/acme/checks/chk-1');
    }
}
