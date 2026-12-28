<?php

// Run from the root of a Pelican checkout holding this plugin in
// plugins/solidping. The panel does not load plugins during tests, so the
// classes are registered here.
$loader = require __DIR__ . '/../../../vendor/autoload.php';
$loader->addPsr4('SolidPing\\Pelican\\Tests\\', __DIR__ . '/');
$loader->addPsr4('SolidPing\\Pelican\\', __DIR__ . '/../src/');
