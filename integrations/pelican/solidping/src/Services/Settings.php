<?php

namespace SolidPing\Pelican\Services;

use App\Traits\EnvironmentWriterTrait;
use Illuminate\Support\Facades\Artisan;
use RuntimeException;
use SensitiveParameter;

/** The plugin's settings, kept in the panel's .env file under SOLIDPING_. */
class Settings
{
    use EnvironmentWriterTrait;

    public function isConfigured(): bool
    {
        return filled(config('solidping.url'))
            && filled(config('solidping.organization'))
            && filled(config('solidping.token'));
    }

    public function isConnected(): bool
    {
        return $this->isConfigured() && filled(config('solidping.check_uid'));
    }

    /** Whether installed and deleted servers must be reported to SolidPing. */
    public function follows(): bool
    {
        return $this->isConnected() && (bool) config('solidping.follow');
    }

    public function assertWritable(): void
    {
        if (!$this->environmentIsWritable()) {
            throw new RuntimeException(trans('solidping::strings.settings.read_only'));
        }
    }

    /** @param array<string, string|bool> $values keys of config/solidping.php */
    public function write(#[SensitiveParameter] array $values): void
    {
        $this->assertWritable();

        $environment = [];
        foreach ($values as $key => $value) {
            $environment['SOLIDPING_' . strtoupper($key)] = is_bool($value) ? ($value ? 'true' : 'false') : $value;
        }

        $this->writeToEnvironment($environment);

        foreach ($values as $key => $value) {
            config()->set("solidping.$key", $value);
        }

        // A queue worker read its configuration when it started.
        Artisan::call('queue:restart');
    }
}
