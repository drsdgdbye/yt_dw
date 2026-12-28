#!/usr/bin/python3 -I
"""Устанавливается администратором. CI может запросить только deploy."""
import fcntl
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.request

ROOT = Path('/var/lib/yt_dw-deploy')
DATA = Path('/var/lib/yt_dw')
ENV = Path('/etc/yt_dw/runtime.env')
REPO = 'drsdgdbye/yt_dw'
IMAGE = 'ghcr.io/' + REPO + '@'
APP, OLD = 'yt_dw', 'yt_dw_previous'
COSIGN = '/usr/local/libexec/yt_dw/cosign'


def version(v):
    if not re.fullmatch(r'v(?:0|[1-9][0-9]{0,8})(?:\.(?:0|[1-9][0-9]{0,8})){2}', v):
        raise ValueError('version')
    return tuple(map(int, v[1:].split('.')))


def validate(v, digest, sha):
    version(v)
    if not re.fullmatch('sha256:[0-9a-f]{64}', digest) or not re.fullmatch('[0-9a-f]{40}', sha):
        raise ValueError('digest or commit')


def run(*args):
    return subprocess.check_output(args, stderr=subprocess.DEVNULL, text=True, timeout=360).strip()


def docker(*args):
    return run('/usr/bin/docker', *args)


def verify(v, digest, sha):
    def api(path):
        with urllib.request.urlopen('https://api.github.com/repos/' + REPO + path, timeout=15) as response:
            return json.load(response)
    tag = api('/git/ref/tags/' + v)['object']
    if tag['type'] != 'commit' or tag['sha'] != sha or api('/compare/' + sha + '...main')['merge_base_commit']['sha'] != sha:
        raise ValueError('release not on main')
    run(COSIGN, 'verify', '--certificate-identity',
        f'https://github.com/{REPO}/.github/workflows/ci-cd.yaml@refs/tags/{v}',
        '--certificate-oidc-issuer', 'https://token.actions.githubusercontent.com',
        '--certificate-github-workflow-sha', sha, '--certificate-github-workflow-trigger', 'push',
        '-a', 'version=' + v, '-a', 'commit=' + sha, IMAGE + digest)


def save(state):
    with tempfile.NamedTemporaryFile(dir=ROOT, mode='w', delete=False) as f:
        json.dump(state, f)
        f.flush()
        os.fsync(f.fileno())
    os.replace(f.name, ROOT / 'state.json')
    fd = os.open(ROOT, os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def inspect(name, field):
    return docker('inspect', '--type=container', '-f', '{{' + field + '}}', name)


def exists(name):
    return bool(docker('ps', '-aq', '--filter', 'name=^/' + name + '$'))


def check(name, release):
    if inspect(name, '.Config.Image') != IMAGE + release[1]:
        raise ValueError('unexpected image')
    if inspect(name, 'range .Mounts}}{{.Source}}:{{.Destination}}{{end') != f'{DATA}:{DATA}':
        raise ValueError('unexpected mounts')


def healthy(release):
    check(APP, release)
    for _ in range(45):
        if inspect(APP, '.State.Running') != 'true' or inspect(APP, '.RestartCount') != '0':
            break
        if release[0] == 'v1.3.3':
            time.sleep(12)
            if inspect(APP, '.State.Running') != 'true' or inspect(APP, '.RestartCount') != '0':
                break
            return
        if inspect(APP, '.State.Health.Status') == 'healthy':
            return
        time.sleep(2)
    raise RuntimeError('not ready')


def restore(state):
    # До переименования старый экземпляр по-прежнему называется yt_dw.
    if exists(OLD):
        check(OLD, state['current'])
        if exists(APP):
            check(APP, state['pending'])
            docker('stop', '-t', '60', APP)
            docker('rm', APP)
        docker('rename', OLD, APP)
    check(APP, state['current'])
    docker('update', '--restart=unless-stopped', APP)
    if inspect(APP, '.State.Running') != 'true':
        docker('start', APP)
    healthy(state['current'])
    state.pop('pending')
    save(state)


def deploy(state, target, manual=False):
    v, digest, sha = target
    validate(*target)
    current = state['current']
    if manual:
        check(APP, current)
    else:
        healthy(current)
    if target == current:
        return
    if not manual:
        if version(v) <= version(state['highest']):
            raise ValueError('stale or conflicting release')
        verify(*target)
    if ENV.is_symlink() or ENV.stat().st_uid != os.geteuid() or ENV.stat().st_mode & 0o077 or not ENV.stat().st_size:
        raise ValueError('unsafe runtime file')
    fields = ENV.read_bytes().splitlines()
    if len(fields)!=2 or not all(any(line.startswith(key+b'=') and len(line)>len(key)+1 for line in fields) for key in (b'TELEGRAM_TOKEN',b'TELEGRAM_ADMIN_IDS')):
        raise ValueError('missing runtime settings')
    if not (DATA / 'statistics.json').is_file() or not manual and shutil.disk_usage(ROOT).free < 2 << 30:
        raise RuntimeError('storage preflight')
    image = IMAGE + digest
    if not manual:
        docker('pull', image)
    docker('image', 'inspect', '-f', '{{.Id}}', image)
    if shutil.disk_usage(ROOT).free < 512 << 20:
        raise RuntimeError('insufficient free disk after pull')
    if exists(OLD):
        check(OLD, state['previous'])
        if inspect(OLD, '.State.Running') != 'false':
            raise RuntimeError('previous instance running')
        docker('rm', OLD)
    state['pending'] = target
    save(state)
    try:
        docker('update', '--restart=no', APP)
        docker('stop', '-t', '60', APP)
        if not manual and inspect(APP, '.State.ExitCode') != '0':
            raise RuntimeError('unclean shutdown')
        docker('rename', APP, OLD)
        docker('create', '--name', APP, '--restart=no', '--network=bridge',
               '--cap-drop=ALL', '--security-opt=no-new-privileges', '--pids-limit=256',
               '--mount', f'type=bind,src={DATA},dst={DATA}', '--env-file', str(ENV),
               '--label', 'org.opencontainers.image.version=' + v, image)
        check(APP, target)
        docker('start', APP)
        healthy(target)
        docker('update', '--restart=unless-stopped', APP)
        save(dict(current=target, previous=current, highest=state['highest'] if manual else v))
    except Exception:
        if 'pending' in json.loads((ROOT / 'state.json').read_text()):
            restore(state)
        raise
    retired = state.get('previous')
    if retired and retired[1] not in (digest, current[1]):
        try:
            docker('image', 'rm', '--no-prune', IMAGE + retired[1])
        except subprocess.SubprocessError:
            print('Retired image retained; check disk usage', file=sys.stderr)


def main(args):
    os.umask(0o077)
    os.environ.clear()
    os.environ.update(PATH='/usr/bin:/bin', HOME=str(ROOT), DOCKER_CONFIG=str(ROOT / 'docker'))
    with (ROOT / 'lock').open('a') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        state = json.loads((ROOT / 'state.json').read_text())
        if 'pending' in state:
            restore(state)
        if args == ['recover']:
            return
        if args == ['rollback']:
            deploy(state, state['previous'], manual=True)
        elif len(args) == 4 and args[0] == 'deploy':
            deploy(state, args[1:])
        else:
            raise ValueError('request')


if __name__ == '__main__':
    try:
        main(sys.argv[1:])
    except Exception as exc:
        print('Deployment failed:', type(exc).__name__, file=sys.stderr)
        sys.exit(1)
