import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

import yaml

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))  # scripts/, for host_bash
import host_bash  # noqa: E402
sys.path.insert(0, str(Path(__file__).resolve().parents[1] / 'test'))  # scripts/test/, for fake_exe
import fake_exe  # noqa: E402

ROOT = Path(__file__).resolve().parents[2]
REPO = "${{ github.repository }}"
BRANCH = "${{ github.ref_name }}"
FULL = "${{ inputs.full }}"
CI_LANE = "${{ inputs.lanes }}"
CI_KEY = (
    "${{ github.event_name == 'pull_request' && format('pr-{0}', github.event.pull_request.number)"
    " || (github.event_name == 'push' && format('push-{0}', github.ref_name)"
    " || format('{0}-{1}-{2}', github.ref_name, inputs.full, inputs.lanes)) }}"
)
APPLE_LANE = "${{ inputs.lane || 'ios' }}"
# The vision lane runs one UI journey per dispatch (#19877); each journey is its own group.
# server-test.yml's compile-only runs (tests: false) are a group of their own (#28208).
SERVER_TESTS = "${{ !inputs.tests && '-build' || '' }}"
VISION_JOURNEY = "${{ inputs.lane == 'vision' && format('-{0}', inputs.vision_journey || 'pairing') || '' }}"


def workflow(filename):
    return yaml.load((ROOT / '.github/workflows' / filename).read_text(), Loader=yaml.BaseLoader)


def group(filename, repo='example/project', branch='main', full='true', lanes='auto', lane='ios', journey='pairing',
          tests='true', event='workflow_dispatch', pr_number='42'):
    template = workflow(filename)['concurrency']['group']
    if event == 'pull_request':
        ci_key = f'pr-{pr_number}'
    elif event == 'push':
        ci_key = f'push-{branch}'
    else:
        ci_key = f'{branch}-{full}-{lanes}'
    return (template.replace(REPO, repo).replace(CI_KEY, ci_key).replace(BRANCH, branch).replace(FULL, full)
            .replace(CI_LANE, lanes).replace(VISION_JOURNEY, '-' + journey if lane == 'vision' else '')
            .replace(APPLE_LANE, lane).replace(SERVER_TESTS, '' if tests == 'true' else '-build'))


class ConcurrencyTests(unittest.TestCase):
    def test_all_manual_entry_points_cancel_same_branch_lane_not_same_commit_key(self):
        for filename, prefix in [('ci.yml', 'ci'), ('apple-test.yml', 'apple'),
                                 ('server-test.yml', 'server'), ('android-test.yml', 'android'),
                                 ('scripts-tests.yml', 'scripts'), ('web-ui-e2e.yml', 'web-ui-e2e')]:
            with self.subTest(filename=filename):
                config = workflow(filename)['concurrency']
                if filename == 'ci.yml':
                    self.assertEqual(config['cancel-in-progress'], "${{ github.event_name != 'push' }}")
                else:
                    self.assertEqual(config['cancel-in-progress'], 'true')
                self.assertTrue(config['group'].startswith(prefix + '-'))
                self.assertIn(REPO, config['group'])
                self.assertIn('github.ref_name', config['group'])
                self.assertNotIn('github.sha', config['group'])
                self.assertNotIn('github.run_id', config['group'])
                self.assertNotIn('${{', group(filename))
                self.assertNotEqual(group(filename, repo='example/project'), group(filename, repo='another/project'))
                self.assertNotEqual(group(filename, branch='main'), group(filename, branch='feature'))

    def test_lanes_and_caller_groups_remain_independent(self):
        self.assertNotEqual(group('ci.yml', full='false', lanes='server'),
                            group('ci.yml', full='false', lanes='android'))
        self.assertNotEqual(group('ci.yml', full='true', lanes='auto'),
                            group('ci.yml', full='false', lanes='auto'))
        self.assertNotEqual(group('ci.yml', event='pull_request', pr_number='10'),
                            group('ci.yml', event='pull_request', pr_number='11'))
        self.assertNotEqual(group('ci.yml', event='push', branch='main'),
                            group('ci.yml', event='workflow_dispatch', branch='main'))
        self.assertNotEqual(group('ci.yml', event='pull_request', pr_number='10'),
                            group('ci.yml', event='push', branch='main'))
        self.assertNotEqual(group('apple-test.yml', lane='ios'), group('apple-test.yml', lane='macos'))
        self.assertNotEqual(group('apple-test.yml', lane='vision', journey='pairing'),
                            group('apple-test.yml', lane='vision', journey='navigation'))
        self.assertEqual(group('apple-test.yml', lane='ios', journey='pairing'),
                         group('apple-test.yml', lane='ios', journey='navigation'))
        self.assertNotEqual(group('ci.yml', lanes='apple'), group('apple-test.yml', lane='ios'))
        # A compile-only server run never cancels one with the test shards, nor the other way round.
        self.assertNotEqual(group('server-test.yml', tests='true'), group('server-test.yml', tests='false'))
        # Stable file prefixes deduplicate direct/reusable lane dispatches without
        # reusing the caller's github.workflow group, which would cancel the caller.
        for filename in ('apple-test.yml', 'server-test.yml', 'android-test.yml', 'scripts-tests.yml'):
            self.assertNotIn('github.workflow', workflow(filename)['concurrency']['group'])
        self.assertEqual(set(workflow('ci.yml')['on']), {'pull_request', 'push', 'workflow_dispatch'})
        self.assertIn('workflow_call', workflow('apple-test.yml')['on'])
        self.assertIn('workflow_dispatch', workflow('apple-test.yml')['on'])

    def test_web_matrix_shards_full_and_core_only_suites(self):
        job = workflow('web-test.yml')['jobs']['web']
        self.assertIn('strategy', job)
        strategy = job['strategy']
        self.assertEqual(int(strategy['max-parallel']), 8)
        self.assertEqual(strategy['fail-fast'], 'false')
        self.assertEqual(strategy['matrix']['shard'], [f'{i}/8' for i in range(1, 9)])
        self.assertEqual(job['env']['PERSONA_WEB_TEST_SHARD'], '${{ matrix.shard }}')

    def test_heavy_matrices_keep_all_shards_with_bounded_parallelism(self):
        for filename, job, maximum, size in [('server-test.yml', 'server', 8, 8),
                                              ('android-test.yml', 'android', 11, 11),
                                              ('scripts-tests.yml', 'scripts', 4, 4)]:
            with self.subTest(filename=filename):
                strategy = workflow(filename)['jobs'][job]['strategy']
                self.assertEqual(int(strategy['max-parallel']), maximum)
                self.assertEqual(strategy['fail-fast'], 'false')
                self.assertEqual(len(next(iter(strategy['matrix'].values()))), size)
        server_build = workflow('server-test.yml')['jobs']['build']['strategy']
        self.assertEqual(int(server_build['max-parallel']), 18)
        self.assertEqual(server_build['fail-fast'], 'false')

    def test_no_linux_workflows_remain_on_ubuntu_latest(self):
        remaining = []
        for path in sorted((ROOT / '.github/workflows').glob('*.yml')):
            data = yaml.load(path.read_text(), Loader=yaml.BaseLoader)
            for job_name, job in (data.get('jobs') or {}).items():
                if job.get('runs-on') == 'ubuntu-latest':
                    remaining.append(f'{path.name}:{job_name}')
                matrix = (job.get('strategy') or {}).get('matrix') or {}
                for entry in matrix.get('include') or []:
                    if isinstance(entry, dict) and 'ubuntu-latest' in entry.values():
                        remaining.append(f'{path.name}:{job_name}:matrix')
                if 'ubuntu-latest' in (matrix.get('os') or []):
                    remaining.append(f'{path.name}:{job_name}:matrix.os')
        self.assertEqual(remaining, [])

    def test_scripts_sh_runs_shared_checks_on_unsharded_and_shard_zero_only(self):
        with tempfile.TemporaryDirectory(prefix='persona-scripts-sh-') as tmp:
            root = Path(tmp)
            (root / 'scripts/ci').mkdir(parents=True)
            (root / 'scripts/release').mkdir(parents=True)
            (root / 'scripts/extensions').mkdir(parents=True)
            (root / 'browser-extension/test').mkdir(parents=True)
            (root / 'bin').mkdir()
            for name in ('scripts.sh', 'common.sh', 'run.py'):
                shutil.copyfile(ROOT / 'scripts/ci' / name, root / 'scripts/ci' / name)
            for rel in (
                'scripts/release/site_language_check.sh',
                'scripts/release/publish.sh',
                'scripts/extensions/package.sh',
            ):
                (root / rel).write_text('#!/usr/bin/env bash\nexit 0\n')
            (root / 'browser-extension/test/sample.test.mjs').write_text('')
            log = root / 'cmd-log.txt'
            fake_exe.write(root / 'bin/node', '#!/usr/bin/env bash\nprintf \'node %s\\n\' "$*" >> "$MOCK_CMD_LOG"\n')
            fake_exe.write(root / 'bin/actionlint', '#!/usr/bin/env bash\nprintf \'actionlint\\n\' >> "$MOCK_CMD_LOG"\n')
            fake_exe.write(
                root / 'bin/python3',
                '#!/usr/bin/env bash\n'
                'if [[ "$1" == */run.py ]]; then\n'
                '  exec ' + sys.executable + ' "$@"\n'
                'fi\n'
                'printf \'python3 %s\\n\' "$*" >> "$MOCK_CMD_LOG"\n',
            )
            base_env = dict(
                os.environ,
                MOCK_CMD_LOG=str(log),
                PATH=str(root / 'bin') + os.pathsep + os.environ.get('PATH', ''),
            )
            base_env.pop('CI_PYTHON_SHARD_INDEX', None)
            base_env.pop('CI_PYTHON_SHARD_COUNT', None)

            for shard, expect_shared in ((None, True), ('0', True), ('1', False), ('3', False)):
                with self.subTest(shard=shard):
                    log.unlink(missing_ok=True)
                    env = dict(base_env)
                    if shard is not None:
                        env['CI_PYTHON_SHARD_INDEX'] = shard
                        env['CI_PYTHON_SHARD_COUNT'] = '4'
                    proc = subprocess.run(
                        [host_bash.bash(), str(root / 'scripts/ci/scripts.sh')],
                        cwd=root,
                        env=env,
                        capture_output=True,
                        text=True,
                        timeout=30,
                    )
                    self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
                    calls = [line.replace(str(root) + '/', '') for line in log.read_text().splitlines()]
                    self.assertIn('python3 scripts/ci/python-tests.py', calls)
                    for shared_cmd in (
                        'node scripts/test/pr_needs_issue_test.mjs',
                        'python3 scripts/i18n/apple_l10n.py check',
                        'python3 scripts/app/android_i18n_check.py',
                        'python3 scripts/app/android_token_baseline.py',
                        'python3 scripts/app/android_motion_baseline.py',
                        'python3 scripts/app/android_slot_order.py',
                        'python3 scripts/app/android_compose_budget.py',
                        'python3 scripts/app/android_nested_throwables.py',
                        'actionlint',
                        'node --test site/worker.test.mjs site/releases.test.mjs site/i18n.test.mjs site/home-layout.test.mjs',
                        'node --test browser-extension/test/sample.test.mjs',
                    ):
                        self.assertEqual(shared_cmd in calls, expect_shared, (shard, shared_cmd, calls))

    def test_web_sh_runs_shared_checks_on_unsharded_and_balances_across_first_three_shards(self):
        with tempfile.TemporaryDirectory(prefix='persona-web-sh-') as tmp:
            root = Path(tmp)
            (root / 'scripts/ci').mkdir(parents=True)
            (root / 'web').mkdir()
            (root / 'bin').mkdir()
            for name in ('web.sh', 'common.sh', 'run.py'):
                shutil.copyfile(ROOT / 'scripts/ci' / name, root / 'scripts/ci' / name)
            log = root / 'npm-log.txt'
            fake_exe.write(root / 'bin/npm', '#!/usr/bin/env bash\nprintf \'%s\\n\' "$*" >> "$MOCK_NPM_LOG"\n')
            base_env = dict(
                os.environ,
                MOCK_NPM_LOG=str(log),
                PATH=str(root / 'bin') + os.pathsep + os.environ.get('PATH', ''),
            )
            base_env.pop('PERSONA_WEB_TEST_SHARD', None)

            cases = (
                (None, True, True, True),
                ('1/1', True, True, True),
                ('1/2', True, True, False),
                ('2/2', False, False, True),
                ('1/8', False, True, False),
                ('2/8', False, False, True),
                ('3/8', True, False, False),
                ('4/8', False, False, False),
                ('8/8', False, False, False),
            )
            for shard, expect_lint, expect_build, expect_core_build in cases:
                with self.subTest(shard=shard):
                    log.unlink(missing_ok=True)
                    env = dict(base_env)
                    if shard is not None:
                        env['PERSONA_WEB_TEST_SHARD'] = shard
                    proc = subprocess.run(
                        [host_bash.bash(), str(root / 'scripts/ci/web.sh')],
                        cwd=root,
                        env=env,
                        capture_output=True,
                        text=True,
                        timeout=30,
                    )
                    self.assertEqual(proc.returncode, 0, proc.stdout + proc.stderr)
                    calls = log.read_text().splitlines()
                    self.assertEqual(calls[0], 'ci --no-audit --no-fund')
                    self.assertIn('test', calls)
                    self.assertIn('run test:core-only', calls)
                    self.assertEqual('run lint' in calls, expect_lint, (shard, calls))
                    for build_cmd in ('run typecheck', 'run build'):
                        self.assertEqual(build_cmd in calls, expect_build, (shard, build_cmd, calls))
                    self.assertEqual('run build:core-only' in calls, expect_core_build, (shard, calls))


if __name__ == '__main__':
    unittest.main()
