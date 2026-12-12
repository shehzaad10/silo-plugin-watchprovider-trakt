#!/usr/bin/env python3
"""Build local review packages. Never publish, install, or contact Trakt."""
import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import platform
import re
import shutil
import subprocess
import tarfile
import zipfile


def digest(data):
    return hashlib.sha256(data).hexdigest()


def without_defaults(value):
    # Protobuf JSON omits scalar defaults the source manifest can spell out.
    if isinstance(value, dict):
        return {re.sub(r'_([a-z])', lambda match: match[1].upper(), key): without_defaults(item) for key, item in value.items()
                if item not in (None, False, '', 0, [], {})}
    if isinstance(value, list):
        return [without_defaults(item) for item in value]
    return value


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--go', default='go')
    parser.add_argument('--output-dir', help='New output directory inside this repository/dist; never overwritten')
    args = parser.parse_args()
    root = Path(__file__).resolve().parent.parent
    os.chdir(root)
    go = shutil.which(args.go)
    if not go:
        parser.error('Go toolchain not found')
    manifest = json.loads(Path('manifest.json').read_text())
    version = manifest['version']
    # Production promotion is deliberately separate from reproducible packaging.
    destination = Path(args.output_dir) if args.output_dir else Path('dist') / ('trakt-' + version + '-review')
    if not destination.resolve().is_relative_to(root / 'dist'):
        parser.error('Output directory must be inside this repository/dist')
    destination.mkdir(exist_ok=False)
    env = dict(os.environ, GOWORK='off', CGO_ENABLED='0')
    flags = '-s -w -X main.version=' + version
    artifacts = {}
    built = {}
    for target in manifest['supported_platforms']:
        target_os, target_arch = target['os'], target['arch']
        name = target_os + '-' + target_arch
        binary_path = destination / ('plugin-' + name)
        subprocess.run([go, 'build', '-mod=readonly', '-trimpath', '-ldflags=' + flags, '-o', str(binary_path), '.'],
                       env=dict(env, GOOS=target_os, GOARCH=target_arch), check=True)
        binary = binary_path.read_bytes()
        built[name] = binary_path
        package_manifest = dict(manifest, checksum=digest(binary))
        encoded = (json.dumps(package_manifest, indent=2) + '\n').encode()
        manifest_path = destination / ('manifest-' + name + '.json')
        manifest_path.write_bytes(encoded)
        archive_path = destination / ('trakt-' + version + '-' + name + '.zip')
        with zipfile.ZipFile(archive_path, 'w', compression=zipfile.ZIP_DEFLATED) as archive:
            for filename, data, mode in [('plugin', binary, 0o100755), ('manifest.json', encoded, 0o100644)]:
                entry = zipfile.ZipInfo(filename, (2026, 1, 1, 0, 0, 0))
                entry.create_system = 3
                entry.external_attr = mode << 16
                entry.compress_type = zipfile.ZIP_DEFLATED
                archive.writestr(entry, data)
        with zipfile.ZipFile(archive_path) as archive:
            assert archive.testzip() is None
            assert archive.namelist() == ['plugin', 'manifest.json']
            assert archive.read('plugin') == binary
            assert json.loads(archive.read('manifest.json')) == package_manifest
            assert (archive.getinfo('plugin').external_attr >> 16) == 0o100755
        for path in (binary_path, manifest_path, archive_path):
            artifacts[path.name] = digest(path.read_bytes())
    native_os = {'Darwin': 'darwin', 'Linux': 'linux'}.get(platform.system())
    native_arch = {'arm64': 'arm64', 'aarch64': 'arm64', 'x86_64': 'amd64'}.get(platform.machine())
    native = built.get(str(native_os) + '-' + str(native_arch))
    if native is None:
        raise RuntimeError('Native platform must be declared to validate runtime manifest')
    runtime = json.loads(subprocess.check_output([str(native.resolve()), 'manifest'], env=env))
    assert runtime['checksum'] == digest(native.read_bytes())
    expected = dict(manifest, checksum=runtime['checksum'])
    assert without_defaults(runtime) == without_defaults(expected), 'Runtime manifest differs from packaged/source manifest'
    # Capture tracked and nonignored source files, including the pre-existing
    # uncommitted work. No .git data, credentials, caches, or research downloads.
    names = set()
    for command in (['git', 'ls-files', '-z'], ['git', 'ls-files', '--others', '--exclude-standard', '-z']):
        names.update(subprocess.check_output(command).decode().split('\0'))
    names = sorted(name for name in names if name and Path(name).is_file() and not name.startswith(('dist/', '.agents/', '.codex/', '.aws/')))
    sources = {name: digest(Path(name).read_bytes()) for name in names}
    source_path = destination / ('trakt-' + version + '-source.tar.gz')
    with tarfile.open(source_path, 'w:gz') as archive:
        for name in names:
            data = Path(name).read_bytes()
            info = tarfile.TarInfo(name)
            info.mode = 0o755 if os.access(name, os.X_OK) else 0o644
            info.size = len(data)
            archive.addfile(info, io.BytesIO(data))
    artifacts[source_path.name] = digest(source_path.read_bytes())
    provenance = {
        'release_status': 'review only; controlled installation testing; best-effort replay protection; deployment requires approval',
        'version': version, 'plugin_id': manifest['plugin_id'],
        'display_name': manifest['presentation']['display_name'],
        'capability_id': manifest['capabilities'][0]['id'],
        'base_revision': subprocess.check_output(['git', 'rev-parse', 'HEAD']).decode().strip(),
        'dirty_worktree': bool(subprocess.check_output(['git', 'status', '--porcelain'])),
        'source_files_sha256': sources,
        'go_version': subprocess.check_output([go, 'version']).decode().strip(),
        'build_host': platform.platform(),
        'build_flags': ['-mod=readonly', '-trimpath', '-ldflags=' + flags],
        'build_environment': {'GOWORK': 'off', 'CGO_ENABLED': '0'},
        'sdk': 'github.com/Silo-Server/silo-plugin-sdk v0.21.0',
        'artifacts_sha256': artifacts,
    }
    provenance_path = destination / 'provenance.json'
    provenance_path.write_text(json.dumps(provenance, indent=2) + '\n')
    artifacts[provenance_path.name] = digest(provenance_path.read_bytes())
    (destination / 'checksums.txt').write_text(''.join(value + '  ' + name + '\n' for name, value in sorted(artifacts.items())))
    (destination / 'REVIEW-ONLY.txt').write_text('Not approved for production installation. Read LIGHTWEIGHT-REVIEW.md and UPGRADE.md in the source archive. No deployment has occurred.\n')
    print(destination.resolve())
    for name, checksum in artifacts.items():
        if name.endswith('.zip'):
            print(checksum, name)


if __name__ == '__main__':
    main()
