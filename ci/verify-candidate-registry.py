#!/usr/bin/env python3
"""Verify actual immutable registry index/children/config and files, no device execution."""
import hashlib,json,os,pathlib,re,subprocess,tempfile,urllib.parse,urllib.request

REPO='thingspanel/thingspanel-connector-sessy-local'
registry='ghcr.io/'+REPO
source=os.environ['GITHUB_SHA']
digest=os.environ['DIGEST']
tag=os.environ['CANDIDATE_TAG']
expected_tag=f'{registry}:candidate-1.0.2-{source}-{os.environ["GITHUB_RUN_ID"]}-{os.environ["GITHUB_RUN_ATTEMPT"]}'
assert re.fullmatch(r'[0-9a-f]{40}',source) and re.fullmatch(r'sha256:[0-9a-f]{64}',digest) and tag==expected_tag
assert subprocess.check_output(['git','rev-parse','HEAD'],text=True).strip()==source
q=urllib.parse.urlencode({'scope':f'repository:{REPO}:pull','service':'ghcr.io'})
with urllib.request.urlopen('https://ghcr.io/token?'+q,timeout=20) as response: token=json.load(response)['token']
accept=', '.join(('application/vnd.oci.image.index.v1+json','application/vnd.docker.distribution.manifest.list.v2+json','application/vnd.oci.image.manifest.v1+json','application/vnd.docker.distribution.manifest.v2+json'))
def manifest(ref,expected):
    req=urllib.request.Request(f'https://ghcr.io/v2/{REPO}/manifests/{ref}',headers={'Authorization':'Bearer '+token,'Accept':accept})
    with urllib.request.urlopen(req,timeout=30) as response:
        raw=response.read(2**20)
        assert response.headers['Docker-Content-Digest']==expected
    assert 'sha256:'+hashlib.sha256(raw).hexdigest()==expected
    return json.loads(raw)
index=manifest(tag.split(':',1)[1],digest)
assert manifest(digest,digest)==index
children=index['manifests']
assert sorted((r['platform']['os'],r['platform']['architecture']) for r in children)==[('linux','amd64'),('linux','arm64')]
out={'version':'1.0.2','source':source,'tag':tag,'index_digest':digest,'image':registry+'@'+digest,'verification':'actual registry digest, local pull and file byte verification; not stock platform/hardware/market release','architectures':{}}
for arch in ('amd64','arm64'):
    child=next(r['digest'] for r in children if r['platform']['architecture']==arch)
    assert re.fullmatch(r'sha256:[0-9a-f]{64}',child)
    child_manifest=manifest(child,child)
    config=child_manifest['config']['digest']; child_ref=registry+'@'+child
    assert re.fullmatch(r'sha256:[0-9a-f]{64}',config)
    subprocess.run(['docker','pull','--platform','linux/'+arch,child_ref],check=True)
    observed=json.loads(subprocess.check_output(['docker','image','inspect',child_ref]))[0]
    c=observed['Config']
    assert observed['Id']==config and observed['Os']=='linux' and observed['Architecture']==arch
    assert c['User']=='65534:65534' and c['Entrypoint']==['/app'] and not c.get('Labels') and not c.get('Volumes') and not c.get('OnBuild')
    cid=subprocess.check_output(['docker','create','--platform','linux/'+arch,child_ref],text=True).strip()
    assert re.fullmatch(r'[0-9a-f]{64}',cid)
    h={}
    try:
        with tempfile.TemporaryDirectory() as dest:
            p=pathlib.Path(dest)
            subprocess.run(['docker','cp',cid+':/licenses',str(p/'licenses')],check=True)
            subprocess.run(['docker','cp',cid+':/app',str(p/'app')],check=True)
            assert (p/'app').is_file() and (p/'app').stat().st_mode & 0o111
            binary=(p/'app').read_bytes();assert binary[:4]==b'\x7fELF'
            for mark in (b'fixture-user',b'fixture-pass',b'fixture-runtime',b'MOCK_SESSY_ROLE'):
                assert mark not in binary, 'fixture credential/marker bundled'
            with subprocess.Popen(['docker','export',cid],stdout=subprocess.PIPE) as proc:
                import tarfile
                with tarfile.open(fileobj=proc.stdout,mode='r|*') as tf:
                    for member in tf:
                        name=member.name.lstrip('./')
                        assert not name.startswith(('fixture/','src/','ci/','root/.git','root/.ssh','root/.docker')), 'fixture or build tree bundled'
                assert proc.wait()==0
            for fn in ('LICENSE','LICENSE_SCOPE.md','NOTICE'):
                raw=pathlib.Path(fn).read_bytes();assert (p/'licenses'/fn).read_bytes()==raw
                h[fn]=hashlib.sha256(raw).hexdigest()
            third=p/'licenses'/'third-party'
            actual=sorted(f.relative_to(third).as_posix() for f in third.rglob('*') if f.is_file())
            expected=sorted(f.relative_to('licenses').as_posix() for f in pathlib.Path('licenses').rglob('*') if f.is_file())
            generated={'go-stdlib-LICENSE.txt':'Go-stdlib-LICENSE','go-stdlib-PATENTS.txt':'Go-stdlib-PATENTS'}
            assert actual==sorted(expected+list(generated))
            for f in expected:assert (third/f).read_bytes()==(pathlib.Path('licenses')/f).read_bytes()
            for f,source_fn in generated.items():assert (third/f).read_bytes()==(pathlib.Path('licenses')/source_fn).read_bytes()
    finally:subprocess.run(['docker','rm',cid],check=True,stdout=subprocess.DEVNULL)
    out['architectures'][arch]={'child_digest':child,'config_digest':config,'user':c['User'],'entrypoint':c['Entrypoint'],'first_party_sha256':h,'third_party_file_count':len(actual),'fixture_markers_absent':True,'pulled_exact':True}
    print('PASS',arch,'registry child/config digest, actual pull, numeric UID/GID, entrypoint, exact first-party and all third-party license files, no fixture markers/tree')
pathlib.Path('candidate-evidence.json').write_text(json.dumps(out,indent=2,sort_keys=True)+'\n')
