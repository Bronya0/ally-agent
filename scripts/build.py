#!/usr/bin/env python3
"""Shared local/CI release builder. Requires Go and Python 3; macOS for DMG."""
import argparse
from contextlib import contextmanager
from datetime import datetime
import json
import os
from pathlib import Path
import platform
import re
import shutil
import struct
import subprocess
import sys
import tarfile
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parent.parent
DIST = ROOT / 'dist'
RELEASE = DIST / 'release'
WINRES = 'github.com/tc-hib/go-winres@v0.3.3'
TOOLS = {'rg': 'ripgrep', 'fd': 'fd'}
TOOL_TARGETS = {
    ('windows', 'amd64'): 'x86_64-pc-windows-msvc.zip',
    ('windows', 'arm64'): 'aarch64-pc-windows-msvc.zip',
    ('linux', 'amd64'): 'x86_64-unknown-linux-musl.tar.gz',
    ('linux', 'arm64'): 'aarch64-unknown-linux-musl.tar.gz',
    ('darwin', 'amd64'): 'x86_64-apple-darwin.tar.gz',
    ('darwin', 'arm64'): 'aarch64-apple-darwin.tar.gz',
}


def run(*args, env=None):
    print('+', ' '.join(map(str, args)), flush=True)
    subprocess.run(list(map(str, args)), cwd=ROOT, env=env, check=True)


def build_env(goos=None, arch=None, extra_ldflags=''):
    env = os.environ.copy()
    env['CGO_ENABLED'] = '0'
    # Cross-architecture builds are CPU-bound and run one after another. The old
    # 2-thread / GOGC=30 pair was sized for 7 GB runners and left most of a
    # modern runner idle; widen it to the cores this machine actually has.
    env.setdefault('GOMAXPROCS', str(os.cpu_count() or 4))
    env.setdefault('GOGC', '100')
    if extra_ldflags:
        inherited = env.get('MYGO_LDFLAGS', '').strip()
        env['MYGO_LDFLAGS'] = ' '.join(value for value in (inherited, extra_ldflags) if value)
    if goos:
        env['GOOS'], env['GOARCH'] = goos, arch
    else:
        env.pop('GOOS', None)
        env.pop('GOARCH', None)
    return env


@contextmanager
def bundled_release_notes(config, release=False):
    """Embed the release event's Markdown in every platform; never retain it locally."""
    path = ROOT / 'resources/release_notes.json'
    original = path.read_bytes()
    notes = {
        'version': release_tag(config) if release else '',
        'body': os.environ.get('ALLY_RELEASE_NOTES_BODY', '').strip() if release else '',
    }
    try:
        path.write_text(json.dumps(notes, ensure_ascii=False), encoding='utf-8')
        yield
    finally:
        path.write_bytes(original)


def extract_tool(tool, goos, arch, destination):
    """Extract the vendored binary without Node, network or host-specific tar."""
    project = TOOLS[tool]
    matches = list((ROOT / 'tools' / project).glob(project + '-*-' + TOOL_TARGETS[(goos, arch)]))
    if len(matches) != 1:
        raise RuntimeError(f'Expected one {project} archive for ' + goos + '/' + arch)
    archive = matches[0]
    binary = tool + '.exe' if goos == 'windows' else tool
    if archive.suffix == '.zip':
        with zipfile.ZipFile(archive) as z:
            names = [n for n in z.namelist() if n.endswith('/' + binary)]
            if len(names) != 1:
                raise RuntimeError(f'Missing/ambiguous {tool} in ' + str(archive))
            data = z.read(names[0])
    else:
        with tarfile.open(archive) as t:
            members = [m for m in t.getmembers() if m.isfile() and m.name.endswith('/' + binary)]
            if len(members) != 1:
                raise RuntimeError(f'Missing/ambiguous {tool} in ' + str(archive))
            data = t.extractfile(members[0]).read()
    destination.parent.mkdir(parents=True, exist_ok=True)
    destination.write_bytes(data)
    destination.chmod(0o755)


def legal_files(destination):
    destination.mkdir(parents=True, exist_ok=True)
    for name in ('LICENSE', 'THIRD_PARTY_NOTICES.md', 'README.md'):
        shutil.copy2(ROOT / name, destination / name)
    for project in TOOLS.values():
        shutil.copytree(ROOT / 'third_party' / project, destination / 'third_party' / project, dirs_exist_ok=True)


def compile_binary(config, goos, arch, destination, build_time=''):
    destination.parent.mkdir(parents=True, exist_ok=True)
    flags = '-s -w -X github.com/egoist/mygo.production=1'
    for field, key in [('packageName', 'name'), ('packageVersion', 'version'), ('packageIdentifier', 'identifier')]:
        flags += ' -X ' + "'github.com/egoist/mygo." + field + '=' + config[key] + "'"
    if build_time:
        flags += ' -X ally-dev/desktop.buildTime=' + build_time
    if goos == 'windows':
        flags += ' -H=windowsgui'
    run('go', 'build', '-trimpath', '-tags', 'mygo_noinspector', '-ldflags', flags,
        '-o', destination, '.', env=build_env(goos, arch))
    destination.chmod(0o755)
    if goos == 'windows':
        numeric = re.match(r'([0-9]+[.][0-9]+[.][0-9]+)', config['version']).group(1) + '.0'
        metadata = {
            # Numeric ID 1: MyGo's notifications and tray load the icon with LoadIcon(instance, 1);
            # a named "APP" icon has no such ID and Windows shows a generic icon instead.
            'RT_GROUP_ICON': {'#1': {'0000': 'icon.png'}},
            'RT_MANIFEST': {'#1': {'0409': {'minimum-os': 'win10', 'execution-level': 'as invoker',
                                          'dpi-awareness': 'per monitor v2', 'long-path-aware': True}}},
            'RT_VERSION': {'#1': {'0409': {'fixed': {'file_version': numeric, 'product_version': numeric},
                'info': {'0409': {'FileDescription': config['name'], 'ProductName': config['name'],
                    'OriginalFilename': destination.name, 'FileVersion': config['version'],
                    'ProductVersion': config['version']}}}}},
        }
        with tempfile.TemporaryDirectory(prefix='ally-winres-') as work:
            spec = Path(work) / 'winres.json'
            shutil.copy2(ROOT / config['icon'], Path(work) / 'icon.png')
            spec.write_text(json.dumps(metadata), encoding='utf-8')
            run('go', 'run', WINRES, 'patch', '--no-backup', '--in', spec, destination, env=build_env())


def release_tag(config):
    tag = os.environ.get('BUILD_TAG', '')
    return tag if re.fullmatch(r'v?[0-9]+[.][0-9]+[.][0-9]+', tag) else config['version']


def verify_archive(archive, goos, arch=None):
    required = {'LICENSE', 'THIRD_PARTY_NOTICES.md', 'README.md',
                'third_party/ripgrep/LICENSE-MIT', 'third_party/ripgrep/UNLICENSE',
                'third_party/fd/LICENSE-MIT', 'third_party/fd/LICENSE-APACHE'}
    if goos == 'windows':
        required |= {'Ally.exe', 'tools/rg.exe', 'tools/fd.exe'}
        with zipfile.ZipFile(archive) as z:
            names = set(z.namelist())
            if not required <= names or any('-setup-' in n for n in names) or z.testzip():
                raise RuntimeError('Invalid Windows portable ZIP: ' + str(archive))
            for name in ('Ally.exe', 'tools/rg.exe', 'tools/fd.exe'):
                data = z.read(name)
                if len(data) < 64 or not data.startswith(b'MZ'):
                    raise RuntimeError('Not a Windows executable: ' + name)
                offset = struct.unpack_from('<I', data, 0x3c)[0]
                if offset + 6 > len(data) or data[offset:offset+4] != b'PE' + bytes(2):
                    raise RuntimeError('Invalid PE header: ' + name)
                machine = struct.unpack_from('<H', data, offset + 4)[0]
                if arch and machine != {'amd64': 0x8664, 'arm64': 0xaa64}[arch]:
                    raise RuntimeError('Wrong Windows architecture for ' + name + ': ' + hex(machine))
    else:
        required |= {'Ally', 'tools/rg', 'tools/fd'}
        with tarfile.open(archive) as t:
            roots = {m.name.split('/')[0] for m in t.getmembers()}
            if len(roots) != 1:
                raise RuntimeError('Linux archive must contain one root folder')
            root = roots.pop()
            names = {m.name for m in t.getmembers()}
            if not {root + '/' + name for name in required} <= names:
                raise RuntimeError('Incomplete Linux archive: ' + str(archive))
            for name in ('Ally', 'tools/rg', 'tools/fd'):
                member = t.getmember(root + '/' + name)
                if not member.mode & 0o111 or t.extractfile(member).read(4) != bytes([127, 69, 76, 70]):
                    raise RuntimeError('Invalid executable or missing execute bits: ' + name)
    print('Verified:', archive, flush=True)


def place_build(source, target):
    """Move a built file onto its fixed name, keeping a running build usable.

    Windows refuses to overwrite a running executable but allows renaming it,
    so the previous build is left as <name>~ and the new one takes the fixed
    name; naming the build after a version instead would hide which file runs.
    """
    try:
        os.replace(source, target)
        return None
    except PermissionError:
        if not os.path.exists(target):
            raise
    aside = str(target) + '~'
    try:
        os.replace(target, aside)
    except PermissionError:
        aside = str(target) + '~' + str(os.getpid())
        os.replace(target, aside)
    try:
        os.replace(source, target)
    except OSError:
        # Keep the previous build at its fixed name when the swap itself fails.
        try:
            os.replace(aside, target)
        except OSError:
            pass
        raise
    return aside


def windows(config, exe_only=False, build_time=''):
    for arch in ((host_arch(),) if exe_only else ('amd64', 'arm64')):
        if build_time:
            windows_arch(config, arch, exe_only, build_time)
        else:
            windows_arch(config, arch, exe_only)


def windows_arch(config, arch, exe_only=False, build_time=''):
    with tempfile.TemporaryDirectory(prefix='ally-windows-', dir=DIST) as work:
        stage = Path(work)
        exe = stage / 'Ally.exe'
        compile_binary(config, 'windows', arch, exe, build_time)
        for tool in TOOLS:
            extract_tool(tool, 'windows', arch, stage / 'tools' / (tool + '.exe'))
        if exe_only:
            target = DIST / 'ally-native.exe'
            aside = place_build(exe, target)
            (DIST / 'tools').mkdir(exist_ok=True)
            for tool in TOOLS:
                path = Path('tools') / (tool + '.exe')
                place_build(stage / path, DIST / path)
            print('Built:', target, flush=True)
            if aside:
                print('The previous build was running; it still is as:', aside, flush=True)
            return
        legal_files(stage)
        archive = RELEASE / ('Ally-' + release_tag(config) + '-windows-' + ('x64' if arch == 'amd64' else arch) + '.zip')
        with zipfile.ZipFile(archive, 'w', compression=zipfile.ZIP_DEFLATED) as z:
            for path in sorted(stage.rglob('*')):
                if path.is_file():
                    z.write(path, path.relative_to(stage))
        verify_archive(archive, 'windows', arch)


def linux(config):
    for arch in ('amd64', 'arm64'):
        name = 'Ally-' + release_tag(config) + '-linux-' + ('x64' if arch == 'amd64' else arch)
        with tempfile.TemporaryDirectory(prefix='ally-linux-', dir=DIST) as work:
            stage = Path(work) / name
            compile_binary(config, 'linux', arch, stage / 'Ally')
            for tool in TOOLS:
                extract_tool(tool, 'linux', arch, stage / 'tools' / tool)
            legal_files(stage)
            with tarfile.open(RELEASE / (name + '.tar.gz'), 'w:gz') as t:
                def archive_mode(member):
                    executable = member.name in (name + '/Ally', name + '/tools/rg', name + '/tools/fd')
                    member.mode = 0o755 if member.isdir() or executable else 0o644
                    return member
                t.add(stage, arcname=name, filter=archive_mode)
            verify_archive(RELEASE / (name + '.tar.gz'), 'linux')


def verify_universal(binary):
    # lipo 一次只接受一个 -verify_arch：macOS 27 把第二个架构当成第二个输入文件
    for arch in ('x86_64', 'arm64'):
        run('lipo', binary, '-verify_arch', arch)


def macos(config):
    if platform.system() != 'Darwin':
        raise RuntimeError('macOS is required for universal binaries, ad-hoc signing and DMG creation.')
    run('go', 'tool', 'mygo', 'build', '-platform', 'darwin/universal', '-skip-dmg',
        '-skip-notarize', '-sign', '-', '-o', 'dist/native', env=build_env())
    app = DIST / 'native/darwin-universal' / (config['name'] + '.app')
    with tempfile.TemporaryDirectory(prefix='ally-macos-', dir=DIST) as work:
        work = Path(work)
        tools = app / 'Contents/MacOS/tools'
        tools.mkdir(parents=True, exist_ok=True)
        for tool in TOOLS:
            for arch in ('amd64', 'arm64'):
                extract_tool(tool, 'darwin', arch, work / arch / tool)
            binary = tools / tool
            run('lipo', '-create', work / 'amd64' / tool, work / 'arm64' / tool, '-output', binary)
            binary.chmod(0o755)
            verify_universal(binary)
        legal_files(app / 'Contents/Resources')
        verify_universal(app / 'Contents/MacOS' / config['name'])
        for name, arch in (('universal', None), ('amd64', 'x86_64'), ('arm64', 'arm64')):
            variant_root = work / ('package-' + name)
            variant_root.mkdir()
            variant = variant_root / app.name
            shutil.copytree(app, variant, symlinks=True)
            executable = variant / 'Contents/MacOS' / config['name']
            variant_tools = [variant / 'Contents/MacOS/tools' / tool for tool in TOOLS]
            if arch:
                for binary in (executable, *variant_tools):
                    thin = variant_root / (binary.name + '.thin')
                    run('lipo', binary, '-thin', arch, '-output', thin)
                    thin.chmod(0o755)
                    os.replace(thin, binary)
                    actual = subprocess.check_output(['lipo', '-archs', str(binary)], text=True).split()
                    if actual != [arch]:
                        raise RuntimeError('Incorrect architecture in ' + str(binary) + ': ' + str(actual))
            else:
                verify_universal(executable)
            for binary in variant_tools:
                if not arch:
                    verify_universal(binary)
                run('codesign', '--force', '--sign', '-', '--timestamp=none', binary)
            run('codesign', '--force', '--deep', '--sign', '-', '--timestamp=none', variant)
            run('codesign', '--verify', '--deep', '--strict', variant)
            dmg_root = variant_root / 'dmg-root'
            dmg_root.mkdir()
            shutil.copytree(variant, dmg_root / variant.name, symlinks=True)
            legal_files(dmg_root)
            (dmg_root / 'Applications').symlink_to('/Applications')
            dmg = RELEASE / ('Ally-' + release_tag(config) + '-macos-' + ('x64' if name == 'amd64' else name) + '.dmg')
            run('hdiutil', 'create', '-volname', 'Ally', '-srcfolder', dmg_root, '-ov', '-format', 'UDZO', dmg)
            run('hdiutil', 'verify', dmg)


def host_arch():
    machine = platform.machine().lower()
    if machine in ('arm64', 'aarch64'):
        return 'arm64'
    if machine in ('amd64', 'x86_64'):
        return 'amd64'
    raise RuntimeError('Unsupported development architecture: ' + machine)


def macos_app(config, build_time=''):
    """Fast local .app for this Mac; no release archives or universal build."""
    arch = host_arch()
    extra_ldflags = '-X ally-dev/desktop.buildTime=' + build_time if build_time else ''
    with tempfile.TemporaryDirectory(prefix='ally-dev-mac-', dir=DIST) as directory:
        stage = Path(directory)
        run('go', 'tool', 'mygo', 'build', '-platform', 'darwin/' + arch,
            '-skip-dmg', '-skip-notarize', '-sign', '-', '-o', stage,
            env=build_env(extra_ldflags=extra_ldflags))
        app = stage / ('darwin-' + arch) / (config['name'] + '.app')
        legal_files(app / 'Contents/Resources')
        for tool in TOOLS:
            binary = app / 'Contents/MacOS/tools' / tool
            extract_tool(tool, 'darwin', arch, binary)
            run('codesign', '--force', '--sign', '-', '--timestamp=none', binary)
        run('codesign', '--force', '--deep', '--sign', '-', '--timestamp=none', app)
        run('codesign', '--verify', '--deep', '--strict', app)
        target = DIST / (config['name'] + '.app')
        if target.is_symlink():
            raise RuntimeError('Refusing to replace symlink: ' + str(target))
        backup = stage / 'previous.app'
        if target.exists():
            os.replace(target, backup)
        try:
            os.replace(app, target)
        except OSError:
            if backup.exists():
                os.replace(backup, target)
            raise
        print('Built:', target, flush=True)


def main():
    if sys.version_info < (3, 9):
        raise RuntimeError('Python 3.9+ is required.')
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('target', choices=['dev', 'release'])
    args = parser.parse_args()
    system = platform.system()
    if args.target == 'release' and system != 'Darwin':
        parser.error('Release packaging requires macOS for signing and DMG creation.')
    if args.target == 'dev' and system not in ('Windows', 'Darwin'):
        parser.error('Local development builds support Windows and macOS.')
    config_path = ROOT / 'mygo.json'
    config = json.loads(config_path.read_text(encoding='utf-8'))
    tag = os.environ.get('BUILD_TAG', '') if args.target == 'release' else ''
    if args.target == 'release' and not re.fullmatch(r'v?[0-9]+[.][0-9]+[.][0-9]+', tag):
        parser.error('Release packaging requires BUILD_TAG (for example v1.28.0); never publish a development version.')
    match = re.fullmatch(r'v?([0-9]+[.][0-9]+[.][0-9]+(?:[-+][0-9A-Za-z.-]+)?)', tag)
    if match:
        config['version'] = match.group(1)
        config_path.write_text(json.dumps(config, ensure_ascii=False, indent=2) + chr(10), encoding='utf-8')
    DIST.mkdir(exist_ok=True)
    (DIST / 'go.mod').write_text('module ally-build-artifacts' + chr(10), encoding='utf-8')
    build_time = datetime.now().astimezone().strftime('%Y-%m-%dT%H:%M') if args.target == 'dev' else ''
    with bundled_release_notes(config, release=args.target == 'release'):
        if args.target == 'dev':
            if system == 'Windows':
                windows(config, exe_only=True, build_time=build_time)
            else:
                macos_app(config, build_time=build_time)
        else:
            RELEASE.mkdir(exist_ok=True)
            windows(config)
            linux(config)
            macos(config)


if __name__ == '__main__':
    try:
        main()
    except (RuntimeError, OSError, subprocess.CalledProcessError) as error:
        print('Build failed: ' + str(error), file=sys.stderr)
        sys.exit(1)
