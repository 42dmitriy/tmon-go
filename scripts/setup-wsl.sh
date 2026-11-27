#!/bin/sh
set -eu
cd /mnt/d/PRJ-CLD/tmon/tmon-go
mkdir -p .tools
if [ ! -x .tools/go/bin/go ]; then
    curl --fail --silent --show-error --location 'https://go.dev/dl/?mode=json' -o .tools/go-releases.json
    python3 - <<'PY'
import json, pathlib, urllib.request, hashlib, tarfile
root = pathlib.Path('.tools')
releases = json.loads((root / 'go-releases.json').read_text())
release = next(r for r in releases if r['stable'])
asset = next(f for f in release['files'] if f['os']=='linux' and f['arch']=='amd64' and f['kind']=='archive')
archive = root / asset['filename']
urllib.request.urlretrieve('https://go.dev/dl/' + asset['filename'], archive)
if hashlib.sha256(archive.read_bytes()).hexdigest() != asset['sha256']:
    raise SystemExit('Go archive checksum mismatch')
with tarfile.open(archive) as tar:
    for member in tar.getmembers():
        path = pathlib.PurePosixPath(member.name)
        if path.is_absolute() or '..' in path.parts or path.parts[0] != 'go':
            raise SystemExit('Unsafe Go archive path')
    tar.extractall(root)
archive.unlink()
print(release['version'])
PY
fi
.tools/go/bin/go version
