#!/usr/bin/env node
// Exercise setup and form submissions in a DOM, with no browser or live API.
const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const path = require('node:path');
const { test } = require('node:test');
const { JSDOM } = require(process.env.BESZEL_BRIDGE_UI_TEST_MODULES ? path.join(process.env.BESZEL_BRIDGE_UI_TEST_MODULES,'jsdom') : 'jsdom');
const root = path.resolve(__dirname,'..');
const html = readFileSync(path.join(root,'beszel_bridge/web/index.html'),'utf8');
const script = readFileSync(path.join(root,'beszel_bridge/web/app.js'),'utf8');
const profiles = [
  {id:'essentials',name:'Essentials',description:'CPU, memory and uptime.',metrics:['cpu_usage']},
  {id:'storage',name:'Storage',description:'Essential readings and disks.',metrics:['smart']},
  {id:'full',name:'Full monitoring',description:'All supported readings.',metrics:[]},
  {id:'custom',name:'Custom',description:'Choose readings.',metrics:[]}
];
function config() {
  return {hub_url:'http://hub:8090',hub_email:'reader@example.test',hub_password:'',hub_ca_file:'/ssl/hub.pem',mqtt_source:'supervisor',mqtt_host:'broker',mqtt_port:1883,mqtt_username:'bridge',mqtt_password:'',mqtt_ca_file:'/ssl/mqtt.pem',mqtt_tls:true,home_assistant_url:'http://ha:8123',home_assistant_token:'',home_assistant_ca_file:'',profile:'full',metrics:['cpu_usage'],group_entities:true,grouping:{smart:false,containers:true,services:false},enable_all_entities:true,history_retention_days:14,publish_only_changes:true,poll_interval:45,stale_after:300,detail_stale_after:86400,include_systems:['sys000000000001'],exclude_systems:['sys000000000002'],component_filters:{containers:{include:['app-*'],exclude:['backup-*']}},disk_aggregate_exclude:[{system:'sys000000000001',filesystem:'duplicate'}],discovery_prefix:'custom_ha',ha_status_topic:'custom/status',system_rules:{sys000000000001:{profile:'storage',grouping:{smart:true},component_filters:{containers:{include:['app-*'],exclude:['backup-*']}}}}};
}
async function app({configured=true,mode='ingress',hash='',settings=config(),failure,legacy=false,notice="",storage={},storageDisabled=false,extraReadings=[],beforeRequest}={}) {
  const dom = new JSDOM(html,{url:'http://bridge.test/'+hash,runScripts:'outside-only'});
  const w=dom.window, calls=[], errors=[];
  let saved={revision:7,config:structuredClone(settings),hub_password_set:configured,mqtt_password_set:configured,home_assistant_token_set:configured};
  let state={configured,revision:saved.revision,paused:false,notice,health:{hub_connected:configured,mqtt_connected:configured,last_sync:'2026-11-15T09:00:00Z'},systems:configured ? [{id:'sys000000000001',name:'Test <server>',status:'up',enabled:true,profile:'storage',components:[{family:'containers',name:'app-web',identity:'app-web'}],entities:[{key:'cpu_usage',name:'CPU',family:'cpu',value:'12.34',unit:'%',available:true,code:'available',expiry:180},...extraReadings],issues:[]}] : []};
  for (const [key,value] of Object.entries(storage)) w.localStorage.setItem(key,value);
  if (storageDisabled) Object.defineProperty(w,'localStorage',{get(){throw new w.DOMException('Storage unavailable','SecurityError');}});
  w.structuredClone=structuredClone;
  w.matchMedia=()=>({matches:false});
  w.scrollTo=()=>{};
  w.HTMLDialogElement.prototype.showModal=function(){this.open=true;};
  w.HTMLDialogElement.prototype.close=function(){this.open=false;};
  w.addEventListener('error',e=>errors.push(e.error));
  let poll;
  w.setInterval=callback=>{poll=callback;return 1;};
  w.fetch=async(url,options={})=>{
    const endpoint=String(url).replace(/^api\//,''), method=options.method || 'GET', body=options.body ? JSON.parse(options.body) : null;
    calls.push({endpoint,method,body});
    await beforeRequest?.({endpoint,method,body});
    if ((legacy && ['test','settings'].includes(endpoint) && body && Object.keys(body).some(key=>!['revision','config','clear_mqtt_password','cleanup_previous'].includes(key))) || (failure && endpoint===failure.endpoint && method!=='GET')) {
      const result=failure?.response || {error:'The request must contain valid Bridge settings.',code:'invalid_request'};
      return {ok:false,status:400,json:async()=>structuredClone(result)};
    }
    let result;
    if(endpoint==='auth') result={mode,authenticated:true};
    else if(endpoint==='session') result={csrf:'test-csrf',version:'test',profiles,families:[{id:'containers',name:'Containers'},{id:'cpu',name:'CPU'}],metrics:[{id:'cpu_usage',name:'CPU usage'}]};
    else if(endpoint==='settings' && method==='PUT') {
      saved={...saved,revision:saved.revision+1,config:structuredClone(body.config)};
      state.configured=true;
      state.revision=saved.revision;
      result=saved;
    } else if(endpoint==='settings') result=saved;
    else if(endpoint==='state') result=state;
    else if(endpoint==='test') result={hub:{ok:true,message:'Hub connected'},mqtt:{ok:true,message:'Broker connected'}};
    else throw Error('Unexpected API request: '+endpoint);
    return {ok:true,status:200,json:async()=>structuredClone(result)};
  };
  w.eval(script);
  const settle=async()=>{for(let i=0;i<4;i++) await new Promise(resolve=>setTimeout(resolve,0));};
  await settle();
  assert.ok(w.document.querySelector('#settings-form,.connection-grid'));
  const externalEdit=changes=>{
    saved={...saved,revision:saved.revision+1,config:{...saved.config,...changes}};
    state.revision=saved.revision;
    return poll();
  };
  return {w,doc:w.document,calls,errors,settle,externalEdit,close:()=>dom.window.close()};
}
function change(a,selector,value){const e=a.doc.querySelector(selector);assert.ok(e,selector);if(e.type==='checkbox')e.checked=value;else e.value=value;e.dispatchEvent(new a.w.Event('change',{bubbles:true}));}
async function save(a,id='settings-form'){a.doc.getElementById(id).requestSubmit();await a.settle();assert.deepEqual(a.errors,[]);return a.calls.findLast(c=>c.endpoint==='settings' && c.method==='PUT').body;}
function isVisible(e){return !e.closest('[hidden]') && ![...e.parentElement.closest('form').querySelectorAll('details:not([open])')].some(d=>d.contains(e));}

test('new setup shows the Hub and automatic broker; optional controls stay closed',async t=>{
  const c=config();Object.assign(c,{profile:'essentials',hub_url:'',hub_email:'',hub_ca_file:'',home_assistant_url:'',home_assistant_ca_file:''});
  const a=await app({configured:false,settings:c});t.after(a.close);
  assert.ok(a.doc.body.classList.contains('setup-mode'));
  assert.equal(a.doc.querySelectorAll('.settings-nav,.stats,.profile-options').length,0);
  assert.equal(a.doc.querySelectorAll('.main-nav [data-page]').length,2);
  assert.equal(a.doc.querySelector('.advanced-settings').open,false);
  const visible=[...a.doc.querySelectorAll('#settings-form input,#settings-form select,#settings-form textarea')].filter(isVisible);
  assert.deepEqual(visible.map(e=>e.name),['hub_url','hub_email','hub_password','mqtt_source','profile']);
  change(a,'[name=mqtt_source]','manual');
  assert.equal(a.doc.querySelector('#manual-mqtt').hidden,false);
  for(const [name,value] of Object.entries({hub_url:'http://hub:8090',hub_email:'new@example.test',hub_password:'new-test-password',mqtt_host:'new-broker'})) a.doc.querySelector(`[name=${name}]`).value=value;
  const request=await save(a);
  assert.equal(request.config.hub_email,'new@example.test');
  assert.equal(request.config.mqtt_source,'manual');
  assert.equal(request.config.profile,'essentials');
  assert.ok(a.doc.querySelector('.connection-grid'));
});

test('a basic edit preserves closed advanced choices and blank stored secrets',async t=>{
  for(const mode of ['ingress','standalone']){
    const original=config();if(mode==='standalone')original.mqtt_source='manual';
    const a=await app({mode,hash:'#settings',settings:original});t.after(a.close);
    a.doc.querySelector('[name=hub_email]').value='changed@example.test';
    const request=await save(a);
    for(const key of ['component_filters','system_rules','grouping','disk_aggregate_exclude','poll_interval','stale_after','detail_stale_after','history_retention_days','discovery_prefix','ha_status_topic','include_systems','exclude_systems','home_assistant_url','home_assistant_ca_file','metrics']) assert.deepEqual(request.config[key],original[key],key+' changed in '+mode);
    assert.equal(request.config.hub_password,'');
    assert.equal(request.config.mqtt_password,'');
    assert.equal(request.config.home_assistant_token,'');
    assert.equal(request.clear_mqtt_password,undefined);
    assert.equal(request.clear_home_assistant_token,undefined);
    assert.ok(!('clear_mqtt_password' in request.config));
    assert.ok(!('clear_home_assistant_token' in request.config));
  }
});

test('connection tests do not save and profile selection shows custom readings',async t=>{
  const a=await app({hash:'#settings'});t.after(a.close);
  change(a,'[name=profile]','custom');
  assert.equal(a.doc.querySelector('#custom-selection').hidden,false);
  assert.match(a.doc.querySelector('#profile-description').textContent,/Choose readings/);
  a.doc.querySelector('[data-action=test-connections]').click();await a.settle();
  assert.equal(a.calls.filter(c=>c.endpoint==='settings' && c.method==='PUT').length,0);
  assert.equal(a.calls.findLast(c=>c.endpoint==='test').body.config.profile,'custom');
  assert.equal(a.doc.querySelector('#test-results').hidden,false);
});

test('system profile edits preserve grouping and name filters inside closed details',async t=>{
  const original=config(),a=await app({settings:original});t.after(a.close);
  assert.equal(a.doc.querySelectorAll('.stats').length,0);
  assert.ok(!a.doc.querySelector('#content').textContent.includes('sys000000000001'));
  assert.equal(a.doc.querySelector('.system-name strong').textContent,'Test <server>');
  a.doc.querySelector('[data-action=system]').click();
  assert.equal(a.doc.querySelector('#modal').open,true);
  assert.ok([...a.doc.querySelectorAll('#system-form details')].every(d=>!d.open));
  change(a,'[name=system-profile]','full');
  const request=await save(a,'system-form'),rule=request.config.system_rules.sys000000000001;
  assert.equal(rule.profile,'full');
  assert.deepEqual(rule.grouping,{smart:true});
  assert.deepEqual(rule.component_filters,original.system_rules.sys000000000001.component_filters);
  assert.deepEqual(request.config.component_filters,original.component_filters);
});

test('component selection preserves inherited patterns and reading explanations stay reachable',async t=>{
  const original=config();
  const rule=original.system_rules.sys000000000001;
  delete rule.component_filters;
  rule.excluded_components=['containers:temporarily-absent'];
  const a=await app({settings:original});t.after(a.close);
  a.doc.querySelector('[data-action=system]').click();
  change(a,'[data-component-id="containers:app-web"]',false);
  const request=await save(a,'system-form');
  const applied=request.config.system_rules.sys000000000001;
  assert.deepEqual(applied.excluded_components,['containers:temporarily-absent','containers:app-web']);
  assert.deepEqual(applied.component_filters,{});
  assert.deepEqual(request.config.component_filters,original.component_filters);
  a.w.location.hash='readings';await a.settle();
  assert.equal(a.doc.querySelector('h1').textContent,'Reading status');
  a.doc.querySelector('[data-action=reading-detail]').click();
  assert.ok(a.doc.querySelector('.reason-row'));
  assert.deepEqual(a.errors,[]);
});

test('reading search updates the load more button along with the row count',async t=>{
  const extraReadings=Array.from({length:150},(_,i)=>({key:`reading_${i}`,name:`Storage reading ${i}`,family:'cpu',code:'available',available:true}));
  const a=await app({extraReadings});t.after(a.close);
  a.w.location.hash='readings';await a.settle();
  const search=a.doc.getElementById('reading-search');
  const find=text=>{
    search.value=text;
    search.dispatchEvent(new a.w.Event('input',{bubbles:true}));
  };
  assert.ok(a.doc.querySelector('[data-action=load-readings]'));
  find('CPU');
  assert.equal(a.doc.querySelector('[data-action=load-readings]'),null);
  assert.equal(a.doc.querySelector('#reading-count').textContent,'1 of 1 readings');
  find('');
  assert.ok(a.doc.querySelector('[data-action=load-readings]'));
});

test('background changes refresh clean settings and preserve a pending edit',async t=>{
  const a=await app({hash:'#settings'});t.after(a.close);
  await a.externalEdit({hub_url:'http://new-hub:8090'});
  assert.equal(a.doc.querySelector('[name=hub_url]').value,'http://new-hub:8090');
  change(a,'[name=hub_email]','pending@example.test');
  await a.externalEdit({hub_url:'http://different-hub:8090'});
  assert.equal(a.doc.querySelector('[name=hub_email]').value,'pending@example.test');
  assert.equal(a.doc.querySelector('[name=hub_url]').value,'http://new-hub:8090');
});

test('a pending connection test preserves the settings page and clears stale results on edit',async t=>{
  let finish;
  const delayed=new Promise(resolve=>{finish=resolve;});
  const a=await app({hash:'#settings',beforeRequest:({endpoint})=>endpoint==='test' ? delayed : undefined});t.after(a.close);
  a.doc.querySelector('[data-action=test-connections]').click();
  a.w.location.hash='overview';await a.settle();
  assert.equal(a.w.location.hash,'#settings');
  finish();await a.settle();
  assert.equal(a.doc.querySelector('#test-results').hidden,false);
  change(a,'[name=hub_email]','pending@example.test');
  assert.equal(a.doc.querySelector('#test-results').hidden,true);
  assert.deepEqual(a.errors,[]);
});


test('older running Bridges accept normal tests and saves without new inactive flags',async t=>{
  const c=config();for(const key of ['home_assistant_url','home_assistant_token','home_assistant_ca_file']) delete c[key];
  const a=await app({hash:'#settings',settings:c,legacy:true});t.after(a.close);
  a.doc.querySelector('[data-action=test-connections]').click();await a.settle();
  assert.equal(a.doc.querySelector('#test-results').hidden,false);
  assert.equal(a.doc.querySelector('.form-error'),null);
  const request=await save(a);
  assert.equal(request.clear_home_assistant_token,undefined);
  assert.equal(request.clear_mqtt_password,undefined);
  assert.equal(a.doc.querySelector('.form-error'),null);
});

test('server validation opens hidden advanced fields and preserves unsaved edits',async t=>{
  const message='Reading expiry must be at least 900 seconds for this update interval.';
  const a=await app({hash:'#settings',failure:{endpoint:'settings',response:{error:message,code:'invalid_settings',fields:{stale_after:message}}}});t.after(a.close);
  a.doc.querySelector('[name=hub_email]').value='unsaved@example.test';
  await save(a);
  const input=a.doc.querySelector('[name=stale_after]');
  assert.equal(a.doc.querySelector('.advanced-settings').open,true);
  assert.equal(input.closest('details').open,true);
  assert.equal(input.getAttribute('aria-invalid'),'true');
  assert.equal(a.doc.activeElement,input);
  assert.equal(a.doc.querySelector('.form-error').textContent,message);
  assert.equal(a.doc.getElementById(input.getAttribute('aria-describedby')).textContent,message);
  assert.equal(a.doc.querySelector('[name=hub_email]').value,'unsaved@example.test');
  input.value='900';input.dispatchEvent(new a.w.Event('input',{bubbles:true}));
  assert.equal(a.doc.querySelector('.form-error'),null);
  assert.equal(input.getAttribute('aria-invalid'),null);
});

test('a fractional number explains the field before testing the connection',async t=>{
  const a=await app({hash:'#settings',mode:'standalone'});t.after(a.close);
  a.doc.querySelector('[name=poll_interval]').value='15.5';
  a.doc.querySelector('[data-action=test-connections]').click();await a.settle();
  assert.equal(a.calls.filter(c=>c.endpoint==='test').length,0);
  assert.match(a.doc.querySelector('.form-error').textContent,/Update interval.*whole number/);
  assert.equal(a.doc.querySelector('[name=poll_interval]').getAttribute('aria-invalid'),'true');
  assert.equal(a.doc.querySelector('.advanced-settings').open,true);
});

test('connection test errors stay visible next to the setting',async t=>{
  const message='MQTT host is required.';
  const c=config();c.mqtt_source='manual';
  const a=await app({hash:'#settings',settings:c,failure:{endpoint:'test',response:{error:message,code:'invalid_settings',fields:{mqtt_host:message}}}});t.after(a.close);
  a.doc.querySelector('[data-action=test-connections]').click();await a.settle();
  assert.equal(a.doc.querySelector('.form-error').textContent,message);
  assert.equal(a.doc.querySelector('[name=mqtt_host]').getAttribute('aria-invalid'),'true');
  assert.equal(a.doc.querySelector('#toast').hidden,true);
  assert.equal(a.doc.querySelector('[data-action=test-connections]').disabled,false);
});

test('explicit password and token clearing flags are still sent when selected',async t=>{
  const c=config();c.mqtt_source='manual';
  const a=await app({hash:'#settings',mode:'standalone',settings:c});t.after(a.close);
  change(a,'[name=clear_mqtt_password]',true);
  change(a,'[name=clear_home_assistant_token]',true);
  const request=await save(a);
  assert.equal(request.clear_mqtt_password,true);
  assert.equal(request.clear_home_assistant_token,true);
  assert.ok(!('clear_home_assistant_token' in request.config));
});

test('a system filter error opens the right textarea in the system dialog',async t=>{
  const message='Containers exclude filter on line 2 is invalid. Use literal names, * or ?.';
  const a=await app({failure:{endpoint:'settings',response:{error:message,code:'invalid_settings',fields:{'system_rules.sys000000000001.component_filters.containers.exclude':message}}}});t.after(a.close);
  a.doc.querySelector('[data-action=system]').click();
  await save(a,'system-form');
  const field=a.doc.querySelector('#system-form [data-filter-exclude]');
  assert.equal(field.getAttribute('aria-invalid'),'true');
  assert.equal(field.closest('details').open,true);
  assert.equal(a.doc.querySelector('#system-form .form-error').textContent,message);
  assert.equal(a.doc.activeElement,field);
});


test('native form submission also shows invalid numbers inside closed Advanced',async t=>{
  const a=await app({hash:'#settings'});t.after(a.close);
  const form=a.doc.getElementById('settings-form');
  assert.equal(form.noValidate,true);
  a.doc.querySelector('[name=poll_interval]').value='15.5';
  form.requestSubmit();await a.settle();
  assert.equal(a.calls.filter(c=>c.endpoint==='settings' && c.method==='PUT').length,0);
  assert.match(a.doc.querySelector('.form-error').textContent,/whole number/);
  assert.equal(a.doc.activeElement,a.doc.querySelector('[name=poll_interval]'));
});


test('successful import notice appears once after opening Settings and stays hidden after reload',async t=>{
  const message='Your existing settings were imported. Manage all Bridge settings here from now on.';
  const key='beszel-bridge-import-notice-seen';
  const a=await app({notice:message});t.after(a.close);
  assert.equal(a.w.localStorage.getItem(key),null,'opening the overview must not mark an unseen notice');
  a.w.location.hash='settings';await a.settle();
  assert.equal(a.doc.querySelector('[data-import-notice]').textContent,message);
  assert.equal(a.w.localStorage.getItem(key),'1');
  a.w.location.hash='overview';await a.settle();
  a.w.location.hash='settings';await a.settle();
  assert.equal(a.doc.querySelector('[data-import-notice]'),null);
  const reloaded=await app({hash:'#settings',notice:message,storage:{[key]:a.w.localStorage.getItem(key)}});t.after(reloaded.close);
  assert.equal(reloaded.doc.querySelector('[data-import-notice]'),null);
  assert.equal(reloaded.doc.querySelector('#content').textContent.includes(message),false);
  assert.equal(a.calls.filter(c=>c.method!=='GET').length,0,'remembering the notice must not change Bridge settings');
});

test('import problems remain visible and blocked storage still prevents repeats during a visit',async t=>{
  const message='Your existing settings were imported. Manage all Bridge settings here from now on.';
  const a=await app({hash:'#settings',notice:message,storageDisabled:true});t.after(a.close);
  assert.ok(a.doc.querySelector('[data-import-notice]'));
  a.w.location.hash='overview';await a.settle();
  a.w.location.hash='settings';await a.settle();
  assert.equal(a.doc.querySelector('[data-import-notice]'),null);
  assert.deepEqual(a.errors,[]);
  const warning='The previous configuration could not be imported. Complete setup here.';
  const b=await app({hash:'#settings',notice:warning,storage:{'beszel-bridge-import-notice-seen':'1'}});t.after(b.close);
  assert.ok(b.doc.querySelector('#content').textContent.includes(warning));
  b.w.location.hash='overview';await b.settle();
  b.w.location.hash='settings';await b.settle();
  assert.ok(b.doc.querySelector('#content').textContent.includes(warning));
});


test('standalone setup exposes manual broker details when importing Supervisor settings',async t=>{
  const original=config();
  const a=await app({hash:'#settings',mode:'standalone',settings:original});t.after(a.close);
  assert.equal(a.doc.querySelector('#manual-mqtt').hidden,false);
  assert.equal(a.doc.querySelector('[name=mqtt_source]').value,'manual');
  a.doc.querySelector('[name=mqtt_host]').value='mqtt.example.test';
  const request=await save(a);
  assert.equal(request.config.mqtt_source,'manual');
  assert.equal(request.config.mqtt_host,'mqtt.example.test');
  assert.equal(request.config.hub_url,original.hub_url);
  assert.deepEqual(request.config.system_rules,original.system_rules);
});

test('an imported direct Home Assistant API connection remains editable in the app',async t=>{
  const a=await app({hash:'#settings',mode:'ingress'});t.after(a.close);
  assert.ok(a.doc.querySelector('[name=home_assistant_url]'));
  change(a,'[name=clear_home_assistant_token]',true);
  a.doc.querySelector('[name=home_assistant_url]').value='';
  const request=await save(a);
  assert.equal(request.config.home_assistant_url,'');
  assert.equal(request.clear_home_assistant_token,true);
});


test('connection fields stay locked until a save or test finishes',async t=>{
  const a=await app({hash:'#settings'});t.after(a.close);
  const form=a.doc.getElementById('settings-form'),email=form.querySelector('[name=hub_email]');
  const testButton=form.querySelector('[data-action=test-connections]');
  testButton.click();
  assert.equal(email.disabled,true,'a connection test must describe the displayed values');
  await a.settle();
  assert.equal(email.disabled,false);
  form.requestSubmit();
  assert.equal(email.disabled,true,'a pending save must not discard newly typed input');
  await a.settle();
  assert.equal(email.disabled,false);
  assert.equal(a.doc.querySelector('[name=hub_email]').disabled,false);
  assert.deepEqual(a.errors,[]);
});

test('failed tests restore editable controls before showing the field error',async t=>{
  const message='Enter an MQTT host.';
  const a=await app({hash:'#settings',failure:{endpoint:'test',response:{error:message,code:'invalid_settings',fields:{mqtt_host:message}}}});t.after(a.close);
  a.doc.querySelector('[data-action=test-connections]').click();
  await a.settle();
  const host=a.doc.querySelector('[name=mqtt_host]');
  assert.equal(host.disabled,false);
  assert.equal(a.doc.querySelector('[name=hub_email]').disabled,false);
  assert.equal(a.doc.querySelector('.form-error').textContent,message);
});

test('an unreachable previous broker needs its own confirmation before it is given up',async t=>{
  const refusals=[
    {error:'Remove this Bridge\u2019s discovery first.',code:'cleanup_required'},
    {error:'The previous MQTT broker could not be reached.',code:'previous_broker_unavailable'}
  ];
  const pending=[];
  const failure={get endpoint(){return pending.length ? 'settings' : '';},get response(){return pending.shift();}};
  const a=await app({hash:'#settings',failure});t.after(a.close);
  const puts=()=>a.calls.filter(c=>c.endpoint==='settings' && c.method==='PUT').map(c=>c.body);
  const answer=async action=>{a.doc.querySelector(`[data-action=${action}]`).click();await a.settle();};
  const submit=async()=>{pending.splice(0,pending.length,...refusals);change(a,'[name=mqtt_host]','new-broker');a.doc.getElementById('settings-form').requestSubmit();await a.settle();};

  await submit();
  assert.match(a.doc.querySelector('#modal-content').textContent,/discovery first/);
  await answer('accept-confirm');
  assert.match(a.doc.querySelector('#modal-content').textContent,/Continue without the previous broker\?.*could not be reached/);
  assert.equal(puts().at(-1).cleanup_previous,true);
  assert.equal(puts().at(-1).forget_previous,undefined);
  // Declining keeps the edit and sends nothing else.
  await answer('cancel-confirm');
  assert.equal(puts().length,2);
  assert.equal(a.doc.querySelector('[name=mqtt_host]').value,'new-broker');

  await submit();await answer('accept-confirm');await answer('accept-confirm');
  assert.equal(puts().at(-1).forget_previous,true);
  assert.equal(puts().at(-1).config.mqtt_host,'new-broker');
  assert.match(a.doc.querySelector('#toast').textContent,/Settings applied/);
  assert.deepEqual(a.errors,[]);
});

test('a refusal that was already confirmed is shown instead of asked again',async t=>{
  const failure={endpoint:'settings',response:{error:'Still refused.',code:'cleanup_required'}};
  const a=await app({hash:'#settings',failure});t.after(a.close);
  a.doc.getElementById('settings-form').requestSubmit();await a.settle();
  a.doc.querySelector('[data-action=accept-confirm]').click();await a.settle();
  assert.equal(a.calls.filter(c=>c.method==='PUT').length,2);
  assert.match(a.doc.querySelector('.form-error').textContent,/Still refused/);
});
