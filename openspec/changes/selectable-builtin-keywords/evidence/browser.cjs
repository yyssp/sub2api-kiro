const {chromium}=require('playwright-core'),fs=require('fs');
(async()=>{
 const credentials=JSON.parse(fs.readFileSync('/tmp/sub2api-security-runtime/admin.json'));const res=await fetch('http://127.0.0.1:48893/api/v1/auth/login',{method:'POST',headers:{'content-type':'application/json'},body:JSON.stringify(credentials)});const login=(await res.json()).data;
 const browser=await chromium.launch({executablePath:'/Applications/Google Chrome Dev.app/Contents/MacOS/Google Chrome Dev',headless:true});const page=await browser.newPage({viewport:{width:1440,height:1080}});page.setDefaultTimeout(30000);const errors=[];page.on('pageerror',e=>errors.push(e.message));
 await page.addInitScript(data=>{localStorage.setItem('auth_token',data.access_token);localStorage.setItem('auth_user',JSON.stringify(data.user));localStorage.setItem('sub2api_locale','zh');localStorage.setItem(`admin_guide_${data.user.id}_${data.user.role}_v4_interactive`,'true')},login);
 await page.goto('http://127.0.0.1:51993/admin/risk-control');await page.getByRole('button',{name:'安全策略词包',exact:true}).click();const panel=page.locator('[data-test=builtin-keywords]');await panel.getByRole('switch').first().waitFor();
 if(await panel.getByRole('switch').count()!==126)throw Error('missing builtin words');
 const toggle=panel.getByRole('switch',{name:'破解教程',exact:true});const enabled=await toggle.getAttribute('aria-checked')==='true';await toggle.click();await page.waitForResponse(r=>r.url().endsWith('/keywords/builtin')&&r.request().method()==='PUT');await page.waitForFunction(()=>!document.querySelector('[data-test=builtin-keywords] [aria-busy=true]'));
 if(await toggle.getAttribute('aria-checked')!==String(!enabled))throw Error('state not saved');
 await panel.getByPlaceholder('搜索内置词条').fill('破解教程');if(await panel.getByRole('switch').count()!==1)throw Error('search failed');
 await toggle.click();await page.waitForResponse(r=>r.url().endsWith('/keywords/builtin')&&r.request().method()==='PUT');await page.waitForFunction(()=>!document.querySelector('[data-test=builtin-keywords] [aria-busy=true]'));
 await panel.getByPlaceholder('搜索内置词条').fill('');const select=panel.locator('.select-trigger');await select.click();await page.getByRole('option',{name:'逆向',exact:true}).click();if(await panel.getByRole('switch').count()>=126)throw Error('category failed');
 await select.click();await page.getByRole('listbox').waitFor();await panel.locator('legend').click();await page.getByRole('listbox').waitFor({state:'hidden'});
 await page.screenshot({path:'/tmp/sub2api-security-runtime/builtin-desktop.png',fullPage:true});
 await page.setViewportSize({width:390,height:844});await page.reload();await page.getByRole('button',{name:'安全策略词包',exact:true}).click();await panel.getByRole('switch').first().waitFor();await page.waitForTimeout(400);await page.screenshot({path:'/tmp/sub2api-security-runtime/builtin-mobile.png',fullPage:false});
 const layout=await page.evaluate(()=>({viewport:innerWidth,scroll:document.documentElement.scrollWidth}));if(layout.scroll>layout.viewport)throw Error('mobile overflow');
 fs.writeFileSync('/tmp/sub2api-security-runtime/builtin-browser-result.json',JSON.stringify({actualApi:true,words:126,togglePersisted:true,search:true,category:true,outsideClose:true,mobile:layout,errors},null,2));await browser.close();if(errors.length)throw Error(errors.join('\n'));console.log('PASS builtin management, selection, filters, outside click, mobile');
})().catch(e=>{console.error(e);process.exit(1)});
