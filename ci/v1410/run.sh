#!/usr/bin/env bash
set -Eeuo pipefail
umask 077
# Do not run on a workstation. This job uses a disposable GitHub-hosted runner.
[[ "${GITHUB_ACTIONS:-}" == true && "${RUNNER_OS:-}" == Linux && "${RUNNER_ARCH:-}" == X64 ]]
[[ "$(id -u)" == 0 ]]
[[ "$TP819_PROJECT" =~ ^tp819-ci-[0-9]+-[0-9]+$ ]]
[[ "$TP819_LAB_DIR" == "$RUNNER_TEMP/$TP819_PROJECT/stack" && "$TP819_EVIDENCE" == "$RUNNER_TEMP/$TP819_PROJECT/evidence" ]]
REPO=$(pwd -P)
CI="$REPO/ci/v1410"
BASE=$(dirname "$TP819_LAB_DIR")
mkdir -m 700 -p "$TP819_LAB_DIR" "$TP819_EVIDENCE" "$BASE/private"
# Only fixed stage statements and validated identifiers reach the uploaded artifact.
E="$TP819_EVIDENCE/acceptance.txt"
: > "$E"
STAGE=initialization
note(){ printf '%s\n' "$*" | tee -a "$E"; }
step(){ STAGE="$1"; shift; note "START $STAGE"; "$@" > "$BASE/private/$STAGE.log" 2>&1; note "PASS $STAGE"; }
finish(){
  rc=$?; set +e
  if ((rc)); then note "FAIL $STAGE exit=$rc (private logs withheld; no later acceptance gates claimed)"; fi
  if [[ -f "$TP819_LAB_DIR/docker-compose.yml" && -f "$TP819_LAB_DIR/.env" ]]; then
    if [[ "$STAGE" == start-official-stack ]]; then
      (cd "$TP819_LAB_DIR" && python3 - <<'PYDIAG'
import subprocess,re
# Classify only fixed error categories. Do not echo log lines or payloads.
for service in ('broker-owner','notification-core','notification-smtp','notification-gateway','encore-api','backend','mosquitto','thingsvis-studio'):
 p=subprocess.run(['docker','compose','logs','--no-color','--tail','100',service],stdout=subprocess.PIPE,stderr=subprocess.DEVNULL,text=True,timeout=12)
 for category,pattern in [('file-permission-denied',r'permission denied|operation not permitted'),('file-missing',r'no such file or directory'),('db-auth-failure',r'password authentication failed'),('connection-refused',r'connection refused'),('tls-error',r'x509:|tls:')]:
  if re.search(pattern,p.stdout,re.I): print(f'DIAG {service} {category}')
PYDIAG
      ) 2>/dev/null >> "$E" || true
    fi
    (cd "$TP819_LAB_DIR" && docker compose ps --format '{{.Service}} {{.State}} {{.Health}}') 2>/dev/null >> "$E"
  fi
  # Runner is ephemeral; stopping only this uniquely named disposable stack.
  docker rm -f "$TP819_PROJECT-simulator" "$TP819_PROJECT-simulator-p1" > /dev/null 2>&1 || true
  docker rm -f "tp-agent-$TP819_PROJECT" > /dev/null 2>&1 || true
  if [[ -f "$TP819_LAB_DIR/docker-compose.yml" && -f "$TP819_LAB_DIR/.env" ]]; then
    (cd "$TP819_LAB_DIR" && docker compose down --volumes --remove-orphans) > /dev/null 2>&1 || true
  fi
  rm -rf -- "$BASE/private" "$TP819_LAB_DIR"
  exit "$rc"
}
trap finish EXIT
note "P044 real platform acceptance: Linux x86_64 GitHub-hosted Docker Engine, no registry/market publication, synthetic fixtures only"
note "source $(git rev-parse HEAD)"
note "installer v1.4.10 commit a2c8b50b8caea78b704056494ee2a0445151c03b (frontend 1.4.10; backend/encore/broker 1.4.9)"
# codeload gzip bytes can differ across regions; verify the actual immutable Git
# object and release tag, then archive just the verified tree.
STAGE=release-source
git init -q "$BASE/private/installer-source"
git -C "$BASE/private/installer-source" remote add origin https://github.com/ThingsPanel/thingspanel-installer.git
step fetch-official-release git -C "$BASE/private/installer-source" fetch --depth=1 origin refs/tags/v1.4.10
STAGE=release-commit
actual=$(git -C "$BASE/private/installer-source" rev-parse 'FETCH_HEAD^{commit}')
[[ "$actual" == 'a2c8b50b8caea78b704056494ee2a0445151c03b' ]]
git -C "$BASE/private/installer-source" archive --format=tar "$actual" | tar -xf - -C "$TP819_LAB_DIR"
note "PASS pinned release tag/commit $actual"
cd "$TP819_LAB_DIR"
step prepare-isolated-stack python3 "$CI/prepare_stack.py" "$PWD"
step native-prepare python3 config/native/prepare.py
# Rendered Compose includes credentials, never write it into evidence.
STAGE=compose-isolation
python3 - <<'PY' > "$BASE/private/compose-isolation.log" 2>&1
import json,subprocess
x=json.loads(subprocess.check_output(['docker','compose','config','--format','json']))
assert not x['services']['postgres'].get('ports') and not x['services']['redis'].get('ports')
for service in x['services'].values():
 for p in service.get('ports',[]): assert p.get('host_ip')=='127.0.0.1'
assert x['networks']['thingspanel_network']['ipam']['config'][0]['subnet']=='172.31.219.0/24'
PY
note 'PASS Compose isolation (loopback only; private DB/Redis/network)'
STAGE=native-private-file-ownership
python3 - <<'PYOWN' > "$BASE/private/native-private-file-ownership.log" 2>&1
import pathlib, stat
root=pathlib.Path('config/native')
b=root/'broker'
s=b.stat()
assert s.st_uid==0 and s.st_gid==1883 and stat.S_IMODE(s.st_mode)==0o750
for name in ('owner.pem','plugin-token','services.json','owner-tokens.json'):
 s=(b/name).stat()
 assert (s.st_uid,s.st_gid,stat.S_IMODE(s.st_mode))==(1883,1883,0o440), name
for p in [*root.glob('notification-*.pem'),root/'internal.key']:
 s=p.stat()
 assert s.st_uid==0 and stat.S_IMODE(s.st_mode)==0o600,p.name
PYOWN
note 'PASS native Linux private file ownership (broker 1883:1883; root-only notification identities)'
step pull-official-images docker compose pull
step native-bootstrap python3 config/native/prepare.py --bootstrap
step start-official-stack docker compose up -d --pull never --wait --wait-timeout 360
step verify-official-platform python3 config/native/prepare.py --verify
STAGE=platform-version
python3 - <<'PY' > "$BASE/private/platform-version.log" 2>&1
import json,urllib.request
p='http://127.0.0.1:58140'
op=urllib.request.build_opener(urllib.request.ProxyHandler({}))
with op.open(p+'/api/v1/sys_version',timeout=15) as r: v=json.load(r)
assert v.get('data',v).get('version')=='v1.4.9'
with op.open(p+'/automation-core/v1/health',timeout=15) as r: h=json.load(r)
assert h['status']=='ok' and h['database']=='ok'
PY
note 'PASS actual platform Web/native APIs, scheduler, notification authentication, backend API v1.4.9'
# Validate the exact official AMD64 Agent binary against the signed release catalog, not a patched candidate.
mkdir -m 700 "$BASE/private/trust" "$BASE/private/catalog"
STAGE=official-agent-verification
python3 - <<'PY' > "$BASE/private/trust-material.log" 2>&1
import pathlib,sys
sys.path.insert(0,str(pathlib.Path('config/native').resolve()))
import update
p=pathlib.Path('../private/trust/official.pem').resolve(); p.write_bytes(update.PLUGIN_TRUST_PEM)
PY
OFFICIAL_CATALOG="$PWD/plugins/connectors/catalog-linux-amd64.json"
step official-signed-catalog python3 tools/plugin_catalog.py verify --trust-root "$BASE/private/trust/official.pem" --catalog "$OFFICIAL_CATALOG"
STAGE=official-catalog-pin
python3 - "$OFFICIAL_CATALOG" <<'PY' > "$BASE/private/catalog-pin.log" 2>&1
import json,sys
c=json.load(open(sys.argv[1])); assert c['release_tag']=='plugin-connectors-v1.0.2' and c['target_platform']=='linux/amd64'
assert c['agent_sha256']=='baf9c6f92c012e97fe4797d029ffd16b3484ccbbcb097ff580699ccd08473656'
PY
step official-agent-download curl --proto '=https' --tlsv1.2 -fLsS --retry 3 --max-time 180 'https://github.com/ThingsPanel/thingspanel-installer/releases/download/plugin-connectors-v1.0.2/tp-agent-linux-amd64' -o "$BASE/private/tp-agent-linux-amd64"
STAGE=official-agent-checksum
printf '%s  %s\n' 'baf9c6f92c012e97fe4797d029ffd16b3484ccbbcb097ff580699ccd08473656' "$BASE/private/tp-agent-linux-amd64" | sha256sum -c --status
chmod 700 "$BASE/private/tp-agent-linux-amd64"
note 'PASS official unmodified linux/amd64 Agent SHA256 baf9c6f92c012e97fe4797d029ffd16b3484ccbbcb097ff580699ccd08473656 (release plugin-connectors-v1.0.2; architecture-specific binary, no embedded VCS revision)'
# Build only a local image. No login, push, registry publication, or marketplace calls.
# This fixture reproduces the official local HTTP protocol on a private
# disposable bridge. No real target, no host port, generated synthetic auth.
STAGE=prepare-local-fixture
mkdir -m 755 "$BASE/private/fixture"
python3 - "$BASE/private/fixture/state.json" <<'PYFIX'
import json,secrets,sys,pathlib
p=pathlib.Path(sys.argv[1]);p.write_text(json.dumps({'username':'fixture-'+secrets.token_hex(8),'password':secrets.token_hex(20),'phase':'baseline'}));p.chmod(0o444)
PYFIX
if [[ -n "${TP819_CANDIDATE_REF:-}" || -n "${TP819_CANDIDATE_CONFIG:-}" ]]; then
  [[ "$TP819_CANDIDATE_REF" =~ ^ghcr\.io/thingspanel/thingspanel-connector-sessy-local@sha256:[0-9a-f]{64}$ && "$TP819_CANDIDATE_CONFIG" =~ ^sha256:[0-9a-f]{64}$ ]]
  step pull-exact-stop-candidate docker pull --platform linux/amd64 "$TP819_CANDIDATE_REF"
  IMAGE=$(docker image inspect "$TP819_CANDIDATE_REF" --format '{{.Id}}')
  [[ "$IMAGE" == "$TP819_CANDIDATE_CONFIG" ]]
  note "PASS immutable published stop candidate $TP819_CANDIDATE_REF exact config $IMAGE (test-only)"
else
  step build-local-image docker build --platform linux/amd64 -t "$TP819_PROJECT-p044:local" "$REPO"
  IMAGE=$(docker image inspect "$TP819_PROJECT-p044:local" --format '{{.Id}}')
fi
STAGE=image-policy
[[ "$IMAGE" =~ ^sha256:[0-9a-f]{64}$ ]]
python3 - "$IMAGE" <<'PY' > "$BASE/private/image-policy.log" 2>&1
import json,subprocess,sys
x=json.loads(subprocess.check_output(['docker','image','inspect',sys.argv[1]]))[0]; assert x['Os']=='linux' and x['Architecture']=='amd64'
c=x['Config']; assert not c.get('Labels') and not c.get('Volumes') and not c.get('OnBuild')
PY
note "PASS actual candidate image $IMAGE linux/amd64; no labels/volumes/onbuild"
# Signed operator catalog with a unique key for this disposable runner only.
step lab-signing-key openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$BASE/private/trust/lab-only-key.pem"
step lab-public-root openssl pkey -in "$BASE/private/trust/lab-only-key.pem" -pubout -out "$BASE/private/trust/lab-only-root.pem"
python3 - "$CI/catalog-entry.json" "$BASE/private/catalog-entry.json" "$IMAGE" <<'PY'
import json,sys
p=json.load(open(sys.argv[1])); p['image_id']=sys.argv[3]; json.dump(p,open(sys.argv[2],'w'))
PY
step lab-sign-catalog python3 tools/plugin_catalog.py publish --key "$BASE/private/trust/lab-only-key.pem" --out "$BASE/private/catalog" --version "$TP819_PROJECT" --plugin-file "$BASE/private/catalog-entry.json"
step lab-verify-catalog python3 tools/plugin_catalog.py verify --trust-root "$BASE/private/trust/lab-only-root.pem" --catalog "$BASE/private/catalog/plugin-catalog.json"
# Simulator has no exposed port; P044's egress allowlist is this one /32 fixture.
step build-simulator bash -c 'cd "$1" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$2" ./ci/v1410/simulator.go' -- "$REPO" "$BASE/private/simulator"
# Container runs nonroot, so make only binary and synthetic fixture directory readable. Mount the binary itself, not private root.
chmod 755 "$BASE/private/simulator"
step start-simulator docker run -d --name "$TP819_PROJECT-simulator" --network "${TP819_PROJECT}_thingspanel_network" --ip 172.31.219.240 --user 65534:65534 --read-only --cap-drop ALL --security-opt no-new-privileges --mount "type=bind,source=$BASE/private/simulator,target=/app,readonly" --mount "type=bind,source=$BASE/private/fixture,target=/fixture,readonly" -e MOCK_SESSY_ROLE=smart-battery --entrypoint /app alpine@sha256:bc21487101ae47172509130ee1092cc273a831968d64b617776d1f69c81e42ab
step start-simulator-p1 docker run -d --name "$TP819_PROJECT-simulator-p1" --network "${TP819_PROJECT}_thingspanel_network" --ip 172.31.219.241 --user 65534:65534 --read-only --cap-drop ALL --security-opt no-new-privileges --mount "type=bind,source=$BASE/private/simulator,target=/app,readonly" --mount "type=bind,source=$BASE/private/fixture,target=/fixture,readonly" -e MOCK_SESSY_ROLE=p1 --entrypoint /app alpine@sha256:bc21487101ae47172509130ee1092cc273a831968d64b617776d1f69c81e42ab
step start-official-agent python3 tools/agent_host.py up --stack-dir "$PWD" --agent-dir "$PWD/.tp-agent" --agent-bin "$BASE/private/tp-agent-linux-amd64" --catalog "$BASE/private/catalog/plugin-catalog.json" --trust-root "$BASE/private/trust/lab-only-root.pem" --agent-image 'registry.cn-hangzhou.aliyuncs.com/thingspanel/thingspanel-go@sha256:eb1409e8804845420f634a74c314ffc6debd580e52c19d4e6ce8cb8d8e7b0281' --network "${TP819_PROJECT}_thingspanel_network" --defer-scope-watcher
STAGE=actual-install
# Capture only fixed, non-secret install fields even on a failing activation.
set +e
python3 "$CI/install.py" > "$BASE/private/install.log" 2>&1
install_rc=$?
set -e
python3 "$CI/install_evidence.py" "$BASE/private/install.log" >> "$E"
grep -E '^PASS (catalog exposes required CIDR operator field without default|missing CIDR stays pending_config without starting plugin|invalid CIDR and IPv4/IPv6 /0 rejected by platform form|explicit isolated fixture CIDR accepted via official config API)$' "$BASE/private/install.log" >> "$E" || true
python3 "$CI/activation_evidence.py" >> "$E"
if ((install_rc)); then exit "$install_rc"; fi
note 'PASS official API install state enabled; not merely a health probe'
STAGE=actual-tenant-discovery-bind
note "START $STAGE"
set +e
python3 "$CI/bind.py" > "$BASE/private/$STAGE.log" 2>&1
bind_rc=$?
set -e
grep -E '^PASS (smart-battery|p1) (access create|external identity discovery|native model config create|real discovery and bind API)$' "$BASE/private/$STAGE.log" >> "$E" || true
if ((bind_rc)); then exit "$bind_rc"; fi
note "PASS $STAGE"
step refresh-broker-scope python3 tools/scope_sync.py once --stack-dir "$PWD"
STAGE=actual-readback-monitor
set +e
python3 "$CI/readback.py" monitor > "$BASE/private/readback.log" 2>&1
readback_rc=$?
set -e
# Accept only the exact, fixed test-gate lines; no raw API payloads or tracebacks.
grep -E '^(PASS|FAIL) (smart-battery|p1) (bound device discovery|baseline current values|recovery current values|history baseline and recovery|online state|unbound device discovery)$' "$BASE/private/readback.log" >> "$E" || true
if ((readback_rc)); then exit "$readback_rc"; fi
note 'PASS actual-readback-monitor'
STAGE=actual-native-stop
set +e
python3 "$CI/control_readback.py" "$IMAGE" > "$BASE/private/control.log" 2>&1
control_rc=$?
set -e
grep -E '^PASS (exact candidate container policy and runtime image|separate fixture IPs and generated scope|baseline no writes|default disabled stop denial|P1 opt-in forbidden|explicit per-asset enabled and fresh monitor|one native stop receipt independent measured zero and fresh current/history|cross tenant denied|revoked binding denied)$' "$BASE/private/control.log" >> "$E" || true
if ((control_rc)); then exit "$control_rc"; fi
note 'PASS actual-native-stop'
step actual-readback-unbind python3 "$CI/readback.py" unbind
note 'PASS both fixture profiles: real tenant discovery and device binding, current & history data, online status, unbind verified'
note 'PASS PLATFORM ACCEPTANCE (synthetic-device test); physical hardware and formal release NOT tested'
