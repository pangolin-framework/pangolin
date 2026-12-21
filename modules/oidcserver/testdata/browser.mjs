import {pathToFileURL} from 'node:url';
import {readFileSync} from 'node:fs';
import assert from 'node:assert/strict';
const {chromium}=await import(pathToFileURL(process.env.OIDC_PLAYWRIGHT));
const browser=await chromium.launch({channel:'chrome',headless:true});
try {
  for (const f of JSON.parse(readFileSync(0,'utf8'))) {
    const ctx=await browser.newContext({ignoreHTTPSErrors:true,javaScriptEnabled:false});
    const page=await ctx.newPage();
    const origin=new URL(f.issuer).origin;
    const headers={Origin:origin,Accept:'application/json'};
    await page.route(/^https:\/\/(one|two)\.example\.org\/cb\?/,route=>route.fulfill({contentType:'text/html',body:'done'}));
    const api=ctx.request;
    assert.equal((await api.get(f.issuer+'/api/v1/oidc-admin/clients')).status(),f.management?401:404);
    assert.equal((await api.get(f.issuer+'/admin/oidc/')).status(),404);
    const stale=await api.post(f.issuer+'/authorize/lost',{headers:{Origin:origin,Accept:f.mode==='headless'?'application/json':'text/html'},form:{csrf:'invalid'}});
    assert.equal(stale.status(),400);
    if(f.mode!=='headless'){
      assert.match(await stale.text(),/無法完成要求/);
      assert.doesNotMatch(await stale.text(),/<form/);
    }else{
      assert.equal((await stale.json()).error,'invalid_request');
    }
    for(const name of ['one','two']){
      const target='https://'+name+'.example.org/cb';
      const start=f.issuer+'/authorize?'+new URLSearchParams({client_id:name,redirect_uri:target,response_type:'code',scope:'openid',state:'state-'+name,code_challenge:f.challenge,code_challenge_method:'S256'});
      let cb;
      if(name==='one'&&f.mode!=='headless'){
        const wrong=new URL(start);
        wrong.searchParams.set('redirect_uri',target+'/unregistered');
        const refused=await page.goto(wrong.href);
        assert.equal(refused.status(),400);
        assert.equal(new URL(page.url()).origin,origin);
        assert.match(await page.locator('main h2').innerText(),/無法完成要求/);
        assert.equal(await page.locator('form').count(),0);
      }
      if(f.mode==='headless'){
        let step=await (await api.get(start,{headers})).json();
        if(name==='one'){
          assert.equal(step.step,'login');
          const login=async recovery=>(await api.post(origin+step.action,{headers,form:{username:'demo',password:'Test-only-3xy!',csrf:step.csrf,recovery}})).json();
          step=await login(f.management?f.recovery:'');
          if(!f.management){
            assert.equal(step.step,'mfa');
            step=await login(f.recovery);
          }
        }
        assert.equal(step.step,'consent');
        const result=await api.post(origin+step.action,{headers,form:{decision:'allow',csrf:step.csrf},maxRedirects:0});
        assert.equal(result.status(),303);
        cb=new URL(result.headers().location);
      }else{
        const doc=await page.goto(start);
        assert.ok(doc.headers()['content-security-policy'].includes("form-action 'self'"));
        if(name==='one'){
          assert.equal(await page.locator('h1').innerText(),f.mode==='replaced'?'Replaced':'Example <Portal>');
          assert.equal(await page.locator('html').getAttribute('data-palette'),'ocean');
          assert.equal(await page.locator('h2').innerText()==='Custom',f.mode==='override');
          assert.equal(await page.locator('img').getAttribute('src'),'/oidc-brand/example.svg');
          assert.equal(await page.locator('html').getAttribute('data-background'),'mist');
          const login=async recovery=>{
            await page.locator('[name=username]').fill('demo');
            await page.locator('[name=password]').fill('Test-only-3xy!');
            if(recovery) await page.locator('[name=recovery]').fill(recovery);
            await page.locator('button').first().click();
          };
          await login(f.management?f.recovery:'');
          if(!f.management&&f.recovery){
            assert.match(await page.locator('h2').innerText(),/第二步/);
            await login(f.recovery);
          }
        }
        await page.locator('[value=allow]').waitFor({timeout:5000});
        assert.match(await page.locator('body').innerText(),/Test <RP>/);
        await page.locator('[value=allow]').click();
        await page.waitForURL(u=>u.origin+u.pathname===target,{timeout:5000});
        cb=new URL(page.url());
      }
      assert.equal(cb.searchParams.get('state'),'state-'+name);
      assert.equal(cb.searchParams.get('iss'),f.issuer);
      const result=await api.post(f.issuer+'/token',{form:{client_id:name,grant_type:'authorization_code',redirect_uri:target,code:cb.searchParams.get('code'),code_verifier:f.verifier}});
      assert.equal(result.status(),200);
      const data=await result.json();
      assert.ok(data.id_token&&data.access_token);
      if(name==='two'&&f.mode!=='headless'){
        await page.goto(start);
        await page.locator('[value=deny]').click();
        await page.waitForURL(u=>u.origin+u.pathname===target,{timeout:5000});
        const refused=new URL(page.url());
        assert.equal(refused.searchParams.get('error'),'access_denied');
        assert.equal(refused.searchParams.has('code'),false);
        for(const [query,reason] of [
          ['post_logout_redirect_uri='+encodeURIComponent(target),'缺少 ID Token 提示'],
          ['id_token_hint=bad.secret.value','ID Token 提示無效'],
          ['id_token_hint='+encodeURIComponent(data.id_token)+'&post_logout_redirect_uri='+encodeURIComponent(target),'登出回呼網址未登記']
        ]){
          const fail=await page.goto(f.issuer+'/logout?'+query);
          assert.equal(fail.status(),400);
          assert.ok((await page.locator('main').innerText()).includes(reason));
          assert.equal(await page.locator('form').count(),0);
          assert.ok(!(await page.content()).includes('bad.secret.value'));
          assert.ok(!(await page.content()).includes(data.id_token));
        }
        await page.goto(f.issuer+'/logout'+(f.management?'?id_token_hint='+encodeURIComponent(data.id_token):'?state=local'));
        await page.locator('[value=logout]').waitFor();
        const [reply]=await Promise.all([page.waitForResponse(r=>r.request().method()==='POST'),page.locator('[value=logout]').click()]);
        assert.equal(reply.status(),200);
        await page.locator('form').waitFor({state:'detached',timeout:5000});
        await page.locator('main h2').waitFor();
        assert.equal(await page.locator('form').count(),0);
        assert.ok(page.url().startsWith(f.issuer+'/logout/'));
      }
    }
    console.log('PASS',f.mode,f.management?'with admin':'no admin');
    await ctx.close();
  }
} finally {await browser.close()}
