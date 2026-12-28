#!/usr/bin/env python3
"""Actual native stock v1.4.10 command and independent synthetic state proof."""
from lab_api import *
from fixture import parse_ts
import re,subprocess,sys
admin,tenant=init()
profiles=read_private('p044-bound.json')['profiles']
project=os.environ['TP819_PROJECT']
assert os.environ.get('GITHUB_ACTIONS')=='true' and os.environ.get('RUNNER_OS')=='Linux' and re.fullmatch(r'tp819-ci-[0-9]+-[0-9]+',project)
assert ROOT==pathlib.Path(os.environ['RUNNER_TEMP'])/project/'stack'
expected_image=sys.argv[1];assert re.fullmatch(r'sha256:[0-9a-f]{64}',expected_image)
ledger=json.loads(subprocess.check_output(['docker','exec','tp-agent-'+project,'cat','/run/agent/state/state.json.activation'],timeout=10))
cid=ledger['instances']['sessy-local']['container_id'];assert re.fullmatch('[0-9a-f]{64}',cid)
x=json.loads(subprocess.check_output(['docker','inspect','--format','{{json .}}',cid],timeout=10))
assert x['Image']==expected_image and x['State']['Running'] is True and x['Config']['User']=='65534:65534'
assert x['HostConfig']['ReadonlyRootfs'] and 'ALL' in x['HostConfig']['CapDrop']
assert [e for e in x['Config']['Env'] if e.startswith('SERVICE_SYNC_INTERVAL=')]==['SERVICE_SYNC_INTERVAL=10s']
assert [e for e in x['Config']['Env'] if e.startswith('SESSY_ALLOWED_CIDRS=')]==['SESSY_ALLOWED_CIDRS=172.31.219.240/32,172.31.219.241/32']
print('PASS exact candidate container policy and runtime image',flush=True)

battery=profiles['smart-battery'];p1=profiles['p1']
assert battery['actual_device_number']!=p1['actual_device_number']
def scope():
    rows=json.loads((ROOT/'config/native/broker/services.json').read_text())
    hits=[r for r in rows if r.get('principal',{}).get('device_id')=='community-backend']
    assert len(hits)==1
    r=hits[0];assert 'devices/command/+/+' in r.get('policy',{}).get('publish',[])
    for p in profiles.values():
        d=api('GET','/api/v1/device/detail/'+p['device_id'],tenant)
        assert d['id']==p['device_id'] and d['device_number']==p['actual_device_number'] and d.get('is_enabled')=='enabled' and d.get('activate_flag')=='active'
        assert p['device_id'] in r.get('allowed_device_ids',[]) and d['tenant_id'] in r.get('allowed_tenant_ids',[])
    for p in ('-simulator','-simulator-p1'):
        ip=subprocess.check_output(['docker','inspect','--format','{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}',project+p],text=True).strip()
        assert ip==('172.31.219.240' if p=='-simulator' else '172.31.219.241')
def observe():
    rows=[]
    for suffix in ('-simulator','-simulator-p1'):
        data=json.loads(subprocess.check_output(['docker','exec',project+suffix,'wget','-qO-','http://127.0.0.1:18081/__lab/control-observation'],timeout=8))
        assert set(data)=={'attempts','writes','stopped','measured'} and type(data['stopped']) is bool and all(type(data[k]) is int for k in ('attempts','writes','measured'))
        rows.append(data)
    return rows
def wait(label,fn,seconds=130):
    end=time.monotonic()+seconds
    while time.monotonic()<end:
        try:
            r=fn()
            if r is not None and r is not False:return r
        except (RuntimeError,TimeoutError,urllib.error.URLError): pass
        time.sleep(2)
    print('FAIL_GATE '+label,flush=True);raise AssertionError('timeout')
def current(p,key,val,after=0):
    rows=api('GET','/api/v1/telemetry/datas/current/'+p['device_id'],tenant)
    matches=[parse_ts(r['ts']) for r in rows if r.get('device_id')==p['device_id'] and r.get('key')==key and type(r.get('value')) in (float,int) and r['value']==val and r.get('ts') is not None]
    return matches[0] if len(matches)==1 and matches[0]>after else None
def history_zero(after):
    now=int(time.time());rows=api('GET','/api/v1/telemetry/datas/history',tenant,query={'device_id':battery['device_id'],'key':'battery_power_w','start_time':now-600,'end_time':now+2})
    return any(r.get('device_id')==battery['device_id'] and r.get('key')=='battery_power_w' and type(r.get('value')) in (float,int) and r['value']==0 and r.get('ts') is not None and parse_ts(r['ts'])>after for r in rows)
def set_enabled(p,enabled):
    cfg={**p['protocol'],'control_enabled':enabled,'control_api_version':'1.1.0'}
    api('PUT','/api/v1/device',tenant,{'id':p['device_id'],'protocol_config':json.dumps(cfg,separators=(',',':'))})
    d=api('GET','/api/v1/device/detail/'+p['device_id'],tenant)
    raw=d['protocol_config'];assert (json.loads(raw) if isinstance(raw,str) else raw)==cfg
def submit(p,token=tenant):
    r=api('POST','/api/v1/command/datas/pub',token,{'device_id':p['device_id'],'identify':'stop_power','value':json.dumps({'confirm':True},separators=(',',':')),'ack_timeout_seconds':30})
    assert r.get('status')=='accepted' and re.fullmatch(r'[A-Za-z0-9-]{16,128}',r.get('message_id',''))
    return r['message_id']
def terminal(p,message,success):
    def check():
        r=api('GET','/api/v1/command/datas/status/'+message,tenant)
        assert r.get('message_id')==message and r.get('device_id')==p['device_id']
        status=r.get('status')
        if status in ('device_reported_success','device_reported_failure','failed','expired','fenced','unknown'):
            if status not in (('device_reported_success',) if success else ('device_reported_failure','failed','expired','fenced')):
                print('FAIL_GATE native terminal '+status,flush=True);raise AssertionError('wrong terminal')
            return status
        return None
    return wait('native terminal receipt',check,100)
def denied(p,before):
    try: m=submit(p)
    except RuntimeError as exc: assert 'HTTP ' in str(exc) or 'returned code ' in str(exc)
    else: terminal(p,m,False)
    assert observe()==before

scope()
print('PASS separate fixture IPs and generated scope',flush=True)
baseline=observe()
assert baseline==[{'attempts':0,'writes':0,'stopped':False,'measured':390},{'attempts':0,'writes':0,'stopped':False,'measured':125}]
print('PASS baseline no writes',flush=True)
# Native command model deliberately present for both, even P1, to ensure
# connector independently rejects firmware/model and default-disabled control.
params=json.dumps([{'data_identifier':'confirm','data_name':'Confirm stop','param_type':'Boolean','data_type':'Boolean'}])
for p in (battery,p1):
    api('POST','/api/v1/device/model/commands',tenant,{'device_template_id':p['template'],'data_name':'Stop power','data_identifier':'stop_power','params':params,'description':'Synthetic only'})
denied(battery,baseline)
print('PASS default disabled stop denial',flush=True)
set_enabled(p1,True)
denied(p1,baseline)
set_enabled(p1,False)
print('PASS P1 opt-in forbidden',flush=True)
enabled_wall=time.time();set_enabled(battery,True)
# Actual stock Agent may disable logs. Do not use log milestones. Authenticated
# tenant persistence, generated broker scope, continued real telemetry after
# enable + bounded multiple reconciliation cycles precede the single deliberate write.
time.sleep(35)
scope()
wait('monitor after opt-in',lambda:current(battery,'battery_power_w',390,enabled_wall))
wait('P1 fresh monitor',lambda:current(p1,'grid_power_w',125,enabled_wall))
assert observe()==baseline
print('PASS explicit per-asset enabled and fresh monitor',flush=True)
submitted_wall=time.time()
message=submit(battery)
assert terminal(battery,message,True)=='device_reported_success'
actual=observe()
assert actual==[{'attempts':1,'writes':1,'stopped':True,'measured':0},baseline[1]]
wait('fresh zero current',lambda:current(battery,'battery_power_w',0,submitted_wall))
wait('fresh zero history',lambda:history_zero(submitted_wall))
assert current(p1,'grid_power_w',125,enabled_wall)
print('PASS one native stop receipt independent measured zero and fresh current/history',flush=True)
other={'email':'tp819-lab-other-p044@example.invalid','password':'Aa9!'+secrets.token_hex(9)}
api('POST','/api/v1/user',admin,{**other,'name':'TP819 P044 Other Tenant','phone_number':'2025550101','remark':'isolated test-only'})
other_token=login(other)
try:api('GET','/api/v1/device/detail/'+battery['device_id'],other_token)
except RuntimeError as exc:assert 'HTTP ' in str(exc) or 'returned code ' in str(exc)
else:raise AssertionError('foreign tenant device read accepted')
try:submit(battery,other_token)
except RuntimeError as exc:assert 'HTTP ' in str(exc) or 'returned code ' in str(exc)
else:raise AssertionError('foreign tenant command accepted')
assert observe()==actual
print('PASS cross tenant denied',flush=True)
set_enabled(battery,False)
denied(battery,actual)
print('PASS revoked binding denied',flush=True)
