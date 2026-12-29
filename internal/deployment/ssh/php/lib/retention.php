<?php

/**
 * @param list<string> $reasons
 * @param list<string> $temporary
 * @return array<string, array<string, mixed>>
 */
function pruneRecords(string $directory, string $identity, array &$reasons, array &$temporary): array
{
    $records = [];

    if (!is_dir($directory)) {
        return $records;
    }

    foreach (new FilesystemIterator($directory) as $entry) {
        $filename = $entry->getFilename();

        if (!str_ends_with($filename, '.json')) {
            // Only prune-owned files are disposable. Deployment writes may hold
            // an otherwise unknown checksum and must remain protected.
            if ($identity === 'release'
                && preg_match('/\A([a-zA-Z0-9][a-zA-Z0-9._-]*)\.json\.(prune-tmp|tmp)-[a-f0-9]{16}\z/', $filename, $match) === 1
                && deploymentValidName($match[1]) && !$entry->isLink() && $entry->isFile()) {
                $owned = $match[2] === 'prune-tmp';

                if (!$owned) {
                    $marker = json_decode((string) file_get_contents($entry->getPathname()), true);
                    $published = "$directory/{$match[1]}.json";
                    $record = !is_link($published) && is_file($published)
                        ? json_decode((string) file_get_contents($published), true) : null;
                    $allowedMarkerKeys = ['release', 'sha256', 'ready', 'pruning', 'http_uid'];
                    $owned = is_array($marker)
                        && array_diff(array_keys($marker), $allowedMarkerKeys) === []
                        && ($marker['pruning'] ?? null) === true && ($marker['ready'] ?? null) === false
                        && ($marker['release'] ?? null) === $match[1]
                        && is_string($marker['sha256'] ?? null)
                        && ($record['sha256'] ?? null) === $marker['sha256'];
                }

                if ($owned) {
                    $temporary[] = $entry->getPathname();

                    continue;
                }
            }
            $reasons[] = "Unrecognized metadata file: $directory/$filename";

            continue;
        }

        $name = substr($filename, 0, -5);

        if (!deploymentValidName($name)) {
            throw new RuntimeException("Invalid metadata filename: $filename");
        }

        deploymentRegularFile($entry->getPathname(), 'metadata', true);
        $object = json_decode((string) file_get_contents($entry->getPathname()), false, 512, JSON_THROW_ON_ERROR);

        if (!$object instanceof stdClass) {
            throw new RuntimeException("Invalid metadata: $filename");
        }

        $record = (array) $object;

        foreach (['release', 'reference', 'activation_pending'] as $field) {
            if (array_key_exists($field, $record) && !deploymentValidName($record[$field])) {
                throw new RuntimeException("Invalid $field in $filename");
            }
        }

        // Older callers used a local archive path as the deployment identity.
        foreach (['deployment', 'archive'] as $field) {
            if (array_key_exists($field, $record) && !is_string($record[$field])) {
                throw new RuntimeException("Invalid $field in $filename");
            }
        }

        if (isset($record[$identity]) && $record[$identity] !== $name) {
            throw new RuntimeException("Metadata identity does not match filename: $filename");
        }

        if (array_key_exists('sha256', $record)) {
            if (!deploymentValidChecksum($record['sha256'])) {
                throw new RuntimeException("Invalid checksum in $filename");
            }
        } else {
            $reasons[] = "Missing checksum in metadata: $directory/$filename";
        }

        if (array_key_exists('http_uid', $record) && (!is_string($record['http_uid']) || !ctype_digit($record['http_uid']))) {
            throw new RuntimeException(sprintf('Invalid PHP runtime UID in %s', $filename));
        }

        foreach (['created_at', 'deployed_at', 'deactivated_at'] as $field) {
            if (array_key_exists($field, $record)) {
                deploymentParseTimestamp($record[$field]) ?? throw new RuntimeException("Invalid $field in $filename");
            }
        }

        if (array_key_exists('ready', $record) && !is_bool($record['ready'])) {
            throw new RuntimeException("Invalid ready flag in $filename");
        }

        if (array_key_exists('pruning', $record)
            && (!is_bool($record['pruning']) || ($record['pruning']
                && (($record['ready'] ?? null) !== false || !isset($record['release'], $record['sha256']))))) {
            throw new RuntimeException("Invalid pruning marker in $filename");
        }

        if (array_key_exists('status', $record) && !is_string($record['status'])) {
            throw new RuntimeException("Invalid status in $filename");
        }

        $records[$name] = $record;
    }

    ksort($records, SORT_STRING);

    return $records;
}

function pruneRemoveTree(string $path): void
{
    // Links include shared data and per-release cache; unlink, never traverse.
    if (is_link($path) || is_file($path)) {
        if (!unlink($path)) {
            throw new RuntimeException("Cannot remove release entry: $path");
        }

        return;
    }

    if (!is_dir($path)) {
        throw new RuntimeException("Unexpected release entry: $path");
    }

    // Only directories need write access to unlink children. Preserve all other
    // mode bits, never chmod files or symlink targets, and only do this after
    // publishing the resumable pruning marker (never during plan validation).
    $mode = fileperms($path) & 07777;

    if (($mode & 0700) !== 0700 && !chmod($path, $mode | 0700)) {
        throw new RuntimeException("Cannot restore directory access: $path");
    }

    foreach (new FilesystemIterator($path) as $entry) {
        pruneRemoveTree($entry->getPathname());
    }

    if (!rmdir($path)) {
        throw new RuntimeException("Cannot remove release directory: $path");
    }
}

function pruneValidateTree(string $path, bool $checkAccess = false): void
{
    if ($checkAccess && (!is_readable($path) || !is_executable($path))) {
        throw new RuntimeException(sprintf('Cannot inspect runtime cache %s. Grant the deployment account read and traverse access, then retry prune.', $path));
    }
    $entries = new FilesystemIterator($path);
    if ($checkAccess && $entries->valid() && !is_writable($path)) {
        throw new RuntimeException(sprintf('Cannot empty runtime cache %s. Grant the deployment account write and traverse access to this directory, then retry prune.', $path));
    }
    foreach ($entries as $entry) {
        if ($entry->isLink() || $entry->isFile()) {
            continue;
        }

        if (!$entry->isDir()) {
            throw new RuntimeException("Unexpected release entry: {$entry->getPathname()}");
        }

        pruneValidateTree($entry->getPathname(), $checkAccess);
    }
}

function pruneMarkRelease(string $file, string $name, string $checksum, ?string $httpUID): void
{
    deploymentDirectory(dirname($file), 0700);
    $marker = ['release' => $name, 'sha256' => $checksum, 'ready' => false, 'pruning' => true];
    if ($httpUID !== null) {
        $marker['http_uid'] = $httpUID;
    }

    deploymentWriteAtomic($file, json_encode($marker, JSON_THROW_ON_ERROR), "pending cleanup for release $name", null, 'prune-tmp');
}

/**
 * Cross-check rollout history against release records and collect any
 * interrupted cleanups that must be resumed.
 *
 * @param array<string, array<string, mixed>> $records
 * @param array<string, array<string, mixed>> $rollouts
 * @param list<string> $reasons
 * @return array{
 *     history: array<string, array<string, array<string, mixed>>>,
 *     history_hashes: array<string, string>,
 *     pending: list<string>,
 * }
 */
function pruneCollectHistory(array $records, array $rollouts, ?string $active, array &$reasons): array
{
    $history = [];
    $historyHashes = [];

    foreach ($rollouts as $reference => $record) {
        // Missing identity is incomplete, not proof of a managed legacy release.
        $name = $record['release'] ?? $record['reference'] ?? null;

        if ($name === null) {
            $reasons[] = "Missing release identity in rollout: $reference";

            continue;
        }

        $history[$name][$reference] = $record;

        if (isset($record['sha256'])) {
            if (isset($historyHashes[$name]) && $historyHashes[$name] !== $record['sha256']) {
                throw new RuntimeException("Inconsistent rollout checksums for release $name");
            }

            $historyHashes[$name] = $record['sha256'];
        }

        if (isset($records[$name]['sha256'], $record['sha256'])
            && $records[$name]['sha256'] !== $record['sha256']) {
            throw new RuntimeException("Inconsistent checksum for release $name");
        }
    }

    // Validate recorded activations even for absent or protected directories.
    $pending = [];

    foreach ($records as $name => $record) {
        if (($record['pruning'] ?? false) === true) {
            if ((string) $name === $active) {
                throw new RuntimeException("Refusing to resume cleanup of active release $name");
            }

            $pending[] = (string) $name;

            continue;
        }

        if (!isset($record['reference'], $record['deployed_at'], $record['sha256'])) {
            continue;
        }

        $event = $rollouts[$record['reference']] ?? null;

        if ($event === null || ($event['status'] ?? null) !== 'successful'
            || ($event['release'] ?? null) !== (string) $name
            || ($event['sha256'] ?? null) !== $record['sha256']
            || ($event['deployed_at'] ?? null) !== $record['deployed_at']) {
            throw new RuntimeException("Inconsistent activation metadata for release $name");
        }
    }

    return [
        'history' => $history,
        'history_hashes' => $historyHashes,
        'pending' => $pending,
    ];
}

/**
 * Determine which releases to remove after applying --keep, active protection,
 * and the PHP realpath_cache_ttl grace period.
 *
 * @param array<string, array<string, mixed>> $records
 * @param array<string, array<string, array<string, mixed>>> $history
 * @param list<string> $pending
 * @param list<string> $reasons
 * @param list<string> $recentDeployments
 * @return list<string>
 */
function pruneSelectRemovalCandidates(
    string $root,
    string $current,
    ?string $active,
    array $records,
    array $history,
    array $pending,
    int $keep,
    array &$reasons,
    array &$recentDeployments,
): array {
    $candidates = [];

    if (is_dir(path_join($root, 'releases'))) {
        foreach (new FilesystemIterator(path_join($root, 'releases')) as $entry) {
            $name = $entry->getFilename();

            if (!deploymentValidName($name) || $entry->isLink() || !$entry->isDir()) {
                $reasons[] = "Unmanaged release entry: $name";

                continue;
            }

            $record = $records[$name] ?? null;
            $events = $history[$name] ?? [];
            $eligible = false;

            if ($record !== null) {
                $eligible = ($record['release'] ?? null) === $name && ($record['ready'] ?? false) === true
                    && !array_key_exists('activation_pending', $record)
                    && isset($record['reference'], $record['deployed_at'], $record['sha256']);
            } elseif (isset($events[$name]) && !array_key_exists('release', $events[$name])) {
                $eligible = true; // Legacy unique rollout directory.
            } else {
                $reasons[] = "Missing metadata for release: $name";
            }

            $latest = null;

            foreach ($events as $reference => $event) {
                if (($event['status'] ?? null) !== 'successful'
                    || ($event['reference'] ?? null) !== (string) $reference || !isset($event['sha256'])
                    || (isset($event['release']) && !isset($event['deployed_at']))
                    || (!isset($event['deployed_at']) && !isset($event['created_at']))) {
                    $eligible = false;

                    continue;
                }

                $time = deploymentParseTimestamp($event['deployed_at'] ?? $event['created_at']);

                if ($latest === null || $time > $latest) {
                    $latest = $time;
                }
            }

            if ($eligible && $latest !== null) {
                $candidates[$name] = $latest;
            }
        }
    }

    uksort($candidates, static fn ($a, $b) => ($candidates[$b] <=> $candidates[$a]) ?: strcmp((string) $a, (string) $b));
    $remove = array_slice(array_keys($candidates), $keep);
    $remove = array_values(array_filter($remove, static fn ($name) => (string) $name !== $active));

    // Workers may still resolve the old release through PHP's realpath cache.
    // For older metadata the last symlink switch is a conservative upper bound.
    $lastSwitch = $active === null ? 0 : deploymentPermissionStat($current)['mtime'];
    $cutoff = time() - max(120, (int) ini_get('realpath_cache_ttl'));

    foreach ($remove as $i => $name) {
        $deactivated = deploymentParseTimestamp($records[$name]['deactivated_at'] ?? null);
        // An older CLI can reactivate the release without clearing this field.
        $lastUse = $deactivated !== null && $deactivated >= $candidates[$name] ? $deactivated->getTimestamp() : $lastSwitch;
        if ($lastUse >= $cutoff) {
            $recentDeployments[] = (string) $name;
            unset($remove[$i]);
        }
    }

    $remove = array_values(array_unique(array_merge($remove, $pending)));
    sort($remove, SORT_STRING);

    return $remove;
}

/**
 * Validate every tree scheduled for deletion, compute metadata/log files to
 * remove per release, and select unreferenced cached artifacts.
 *
 * @param list<string> $remove
 * @param array<string, array<string, mixed>> $records
 * @param array<string, array<string, mixed>> $rollouts
 * @param array<string, array<string, array<string, mixed>>> $history
 * @param list<string> $reasons
 * @return array{
 *     files: array<string, array<string, true>>,
 *     deployments: list<array{reference: string}>,
 *     artifacts: list<string>,
 * }
 */
function pruneBuildRemovalPlan(
    string $root,
    string $state,
    array $remove,
    array $records,
    array $rollouts,
    array $history,
    array &$reasons,
): array {
    $files = [];
    $deployments = [];
    $retainedRecords = $records;

    foreach ($remove as $name) {
        // Runtime is owned by the same managed release, not an independent
        // retention candidate. Unknown runtime entries are never inspected.
        $release = path_join($root, 'releases', $name);
        if (deploymentRealDirectory($release)) {
            pruneValidateTree($release);
        }
        $runtime = path_join($root, 'runtime', $name);
        if (deploymentRealDirectory($runtime)) {
            pruneValidateTree($runtime, isset($records[$name]['http_uid']));
        }

        $files[$name] = [];
        unset($retainedRecords[$name]);

        $logNames = [$name];

        foreach ($history[$name] ?? [] as $reference => $event) {
            $files[$name][path_join($state, 'rollouts', "$reference.json")] = true;
            $logNames[] = $reference;
            unset($rollouts[$reference]);
        }

        foreach ($logNames as $logName) {
            // Do not remove a legacy rollout log that is another retained release's helper log.
            if ($logName != $name && file_exists(path_join($root, 'releases', $logName)) && !in_array($logName, $remove, true)) {
                continue;
            }

            $path = path_join($state, 'logs', "$logName.log");

            if (deploymentRegularFile($path, 'deployment log')) {
                $files[$name][$path] = true;
            }
        }

        $deployments[] = ['reference' => (string) $name];
    }

    $retainedHashes = [];

    foreach (array_merge(array_values($retainedRecords), array_values($rollouts)) as $record) {
        if (isset($record['sha256'])) {
            $retainedHashes[$record['sha256']] = true;
        }
    }

    $reasons = array_values(array_unique($reasons));
    sort($reasons, SORT_STRING);

    $artifacts = [];

    if (is_dir("$state/artifacts")) {
        foreach (new FilesystemIterator("$state/artifacts") as $entry) {
            if (preg_match('/\A([a-f0-9]{64})\.tar\.gz\z/', $entry->getFilename(), $match) !== 1) {
                continue;
            }

            deploymentRegularFile($entry->getPathname(), 'cached artifact', true);

            if ($reasons === [] && !isset($retainedHashes[$match[1]])) {
                $artifacts[] = $entry->getFilename();
            }
        }
    }

    sort($artifacts, SORT_STRING);

    return [
        'files' => $files,
        'deployments' => $deployments,
        'artifacts' => $artifacts,
    ];
}

/**
 * Verify under the deployment lock that the confirmed dry-run preview still
 * matches the actual removal plan before deleting anything.
 *
 * @param array<string, mixed> $expected
 * @param array<string, mixed> $result
 */
function pruneAssertExpectedPlan(array $expected, array $result): void
{
    $expectedReleases = array_column($expected['deployments'] ?? [], 'reference');
    $actualReleases = array_column($result['deployments'], 'reference');
    $expectedArtifacts = $expected['artifacts'] ?? [];
    sort($expectedReleases, SORT_STRING);
    sort($actualReleases, SORT_STRING);
    sort($expectedArtifacts, SORT_STRING);

    if ($expectedReleases !== $actualReleases || $expectedArtifacts !== $result['artifacts']) {
        throw new RuntimeException('cannot prune deployments: cleanup plan changed, run prune again to review it');
    }
}

/**
 * Execute a validated removal plan, persisting resumable markers before
 * deleting each release and recording confirmed progress as items succeed.
 *
 * @param list<string> $temporary
 * @param list<string> $remove
 * @param array<string, array<string, mixed>> $records
 * @param array<string, string> $historyHashes
 * @param array<string, array<string, true>> $files
 * @param list<string> $artifacts
 * @param array<string, mixed> $progress
 */
function pruneExecutePlan(
    string $root,
    string $state,
    array $temporary,
    array $remove,
    array $records,
    array $historyHashes,
    array $files,
    array $artifacts,
    array &$progress,
): void {
    foreach ($temporary as $path) {
        if (!unlink($path)) {
            throw new RuntimeException("Cannot remove abandoned pruning metadata: $path");
        }
    }

    foreach ($remove as $name) {
        // Persist intent first; ready=false also blocks rollout reuse after
        // an interruption. Keep the marker until every related file is gone.
        $marker = path_join($state, 'releases', "$name.json");
        $httpUID = $records[$name]['http_uid'] ?? null;
        pruneMarkRelease($marker, (string) $name, $records[$name]['sha256'] ?? $historyHashes[$name], $httpUID);
        $progress['incomplete_deployments'] = [(string) $name];

        $release = path_join($root, 'releases', $name);
        if (deploymentRealDirectory($release)) {
            pruneRemoveTree($release);
        }

        $runtime = path_join($root, 'runtime', $name);
        if (deploymentRealDirectory($runtime)) {
            if ($httpUID === null) {
                pruneRemoveTree($runtime);
            } else {
                // PHP owns some cache entries. Delete using the inherited
                // ACLs without changing permissions on mutable paths.
                deploymentRun(['find', '-P', $runtime, '-depth', '-delete'], $root);
            }
        }

        foreach (array_keys($files[$name]) as $path) {
            if (!unlink($path)) {
                throw new RuntimeException("Cannot remove deployment metadata or log: $path");
            }
        }

        if (!unlink($marker)) {
            throw new RuntimeException("Cannot remove completed cleanup marker: $marker");
        }
        $progress['deployments'][] = ['reference' => (string) $name];
        $progress['incomplete_deployments'] = [];
    }

    foreach ($artifacts as $filename) {
        if (!unlink(path_join($state, 'artifacts', $filename))) {
            throw new RuntimeException("Cannot remove cached artifact: $filename");
        }
        $progress['artifacts'][] = $filename;
    }
}

/**
 * @param array<string, mixed> $input
 * @param array<string, mixed> $progress
 * @return array<string, mixed>
 */
function prunePlan(array $input, array &$progress): array
{
    $root = deploymentRoot($input);

    if (!is_int($input['keep'] ?? null) || $input['keep'] < 0 || !is_bool($input['dry_run'] ?? null)) {
        throw new RuntimeException('Invalid prune input');
    }

    $current = deploymentCurrentPath($input, $root);
    $result = ['deployments' => [], 'artifacts' => []];
    $state = deploymentStatePath($root);

    if (!deploymentRealDirectory($root) || !deploymentRealDirectory($state)) {
        return $result;
    }

    deploymentRegularFile(path_join($state, 'deployment.lock'), 'deployment lock', true);
    $lock = deploymentLock($root, 'r+');

    try {
        foreach ([
            path_join($root, 'releases'),
            path_join($root, 'runtime'),
            path_join($state, 'releases'),
            path_join($state, 'rollouts'),
            path_join($state, 'logs'),
            path_join($state, 'artifacts'),
        ] as $directory) {
            deploymentRealDirectory($directory);
        }

        $active = deploymentActiveRelease($root, $current);
        $active = $active === null ? null : basename($active);

        $reasons = &$progress['artifact_skip_reasons'];
        $temporary = [];
        $records = pruneRecords("$state/releases", 'release', $reasons, $temporary);
        $rollouts = pruneRecords("$state/rollouts", 'reference', $reasons, $temporary);

        $collected = pruneCollectHistory($records, $rollouts, $active, $reasons);
        $recentDeployments = [];
        $remove = pruneSelectRemovalCandidates(
            $root,
            $current,
            $active,
            $records,
            $collected['history'],
            $collected['pending'],
            $input['keep'],
            $reasons,
            $recentDeployments,
        );
        if ($recentDeployments !== []) {
            $result['recent_deployments'] = $recentDeployments;
        }

        $plan = pruneBuildRemovalPlan($root, $state, $remove, $records, $rollouts, $collected['history'], $reasons);
        $result['deployments'] = $plan['deployments'];
        $result['artifacts'] = $plan['artifacts'];
        $result['artifact_skip_reasons'] = $reasons;

        // Compare under the deployment lock, before any cleanup or marker writes.
        if (isset($input['expected_plan'])) {
            pruneAssertExpectedPlan($input['expected_plan'], $result);
        }

        // The entire plan, including logs and cached archives, is validated first.
        if (!$input['dry_run']) {
            pruneExecutePlan(
                $root,
                $state,
                $temporary,
                $remove,
                $records,
                $collected['history_hashes'],
                $plan['files'],
                $result['artifacts'],
                $progress,
            );
        }

        return $result;
    } finally {
        fclose($lock);
    }
}
