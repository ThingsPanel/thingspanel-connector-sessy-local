"""Private per-run mock access credentials and exact model fixtures."""
import hashlib
import json
import os
from pathlib import Path
from datetime import datetime

ROOT=Path(__file__).resolve().parents[2]
KINDS=('p1',)
EXPECTED={
 'smart-battery':{
  'baseline':{'battery_power_w':-610,'soc_pct':42,'charged_energy_kwh':7.25,'discharged_energy_kwh':1.25,'voltage_l1_v':229,'voltage_l2_v':0,'voltage_l3_v':233.5},
  'recovery':{'battery_power_w':390,'soc_pct':43,'charged_energy_kwh':7.35,'discharged_energy_kwh':1.3,'voltage_l1_v':229.3,'voltage_l2_v':0,'voltage_l3_v':233}
 },
 'p1':{
  'baseline':{'grid_power_w':-350,'import_energy_kwh':4,'export_energy_kwh':5.5,'net_energy_kwh':-1.5,
              'voltage_l1_v':230,'voltage_l2_v':0,'voltage_l3_v':231,'current_l1_a':1.3,'current_l2_a':0,'current_l3_a':2.3},
  'recovery':{'grid_power_w':125,'import_energy_kwh':4.3,'export_energy_kwh':5.7,'net_energy_kwh':-1.4,
              'voltage_l1_v':0,'voltage_l2_v':230.5,'voltage_l3_v':0,'current_l1_a':0,'current_l2_a':1.4,'current_l3_a':0}
 }
}
for phase in ('baseline','recovery'):
 for i in range(1,4):
  for field in ('current','voltage'):
   EXPECTED['p1'][phase][f'{field}_l{i}_zero_or_unavailable']=(i==2 if phase=='baseline' else i!=2)

def private_state_path():
    return Path(os.environ['TP819_LAB_DIR']).parent/'private'/'fixture'/'state.json'
def voucher_for(kind):
    example='battery' if kind=='smart-battery' else 'p1'
    obj=json.loads((ROOT/'examples'/(example+'-voucher.json')).read_text())
    obj['sessy_config'].update(base_url='http://172.31.219.240:18081',physical_id='ci-'+kind,interval_seconds=10,timeout_seconds=5)
    if kind=='smart-battery':
        auth=json.loads(private_state_path().read_text())
        obj['auth_username']=auth['username']; obj['auth_password']=auth['password']
    return json.dumps(obj,separators=(',',':'))
def number_for(kind):
    return 'sessy-'+hashlib.sha256((kind+'\0ci-'+kind).encode()).hexdigest()[:24]
def phase_write(phase):
    assert phase in ('baseline','invalid','recovery')
    p=private_state_path(); tmp=p.with_name('state.tmp')
    assert not tmp.exists() and p.is_file()
    data=json.loads(p.read_text());data['phase']=phase
    tmp.write_text(json.dumps(data));tmp.chmod(0o444);tmp.replace(p)
def model_fields(kind):
    doc=json.loads((Path(__file__).resolve().parent/'T151-sessy-p1.json').read_text())
    assert doc['task_id']=='T151' and len(doc['profiles'])==1 and kind=='p1'
    fields=doc['profiles'][0]['model_draft']['fields']
    assert len(fields)==16 and {f['identifier'] for f in fields}==set(EXPECTED[kind]['baseline'])
    assert sum(f['valueType']['kind']=='BOOL' for f in fields)==6
    for f in fields:
        k=f['identifier']; v=EXPECTED[kind]['baseline'][k]
        assert f['kind']=='TELEMETRY' and f['access']=={'read':True,'write':False,'observe':True}
        assert f['valueType']['kind']==('BOOL' if isinstance(v,bool) else 'NUMBER')
        yield {'data_identifier':k,'data_name':k,'unit':f['unit'],'data_type':'Boolean' if isinstance(v,bool) else 'Number','read_write_flag':'R','description':'T151 exact draft field'}
def parse_ts(x):
    if isinstance(x,bool):raise ValueError('invalid timestamp')
    if isinstance(x,(int,float)):return float(x)/1000 if abs(x)>1e11 else float(x)
    try:return parse_ts(float(x))
    except ValueError:
        d=datetime.fromisoformat(x.replace('Z','+00:00'))
        if d.tzinfo is None:raise ValueError('missing timezone')
        return d.timestamp()
