// Optional development check. Requires Playwright Core and its Chromium browser.
// Run after building the standalone HTML. No packages are shipped with the page.
const {chromium} = require('playwright-core');
const assert = require('node:assert/strict');
const {pathToFileURL} = require('node:url');
const {resolve} = require('node:path');
const fs = require('node:fs');
const url = pathToFileURL(resolve('bin/logfalcon-demo.html')).href;

async function test(browser, width, height) {
  const mobile = width < 700;
  const context = await browser.newContext({viewport: {width, height}, isMobile: mobile,
    hasTouch: mobile, reducedMotion: 'reduce', offline: true});
  const page = await context.newPage();
  page.setDefaultTimeout(6000);
  const errors = [];
  page.on('pageerror', e => errors.push(e.message));
  page.on('console', m => { if (m.type() === 'error') errors.push(m.text().slice(0,300)); });
  page.on('request', r => { if (/^https?:/.test(r.url())) errors.push(r.url()); });
  try {
    await page.goto(url);
    await page.waitForSelector('#run:enabled');
    for (const id of ['copy', 'append', 'repeat', 'changed', 'truncated', 'interrupted']) {
      if (mobile) await page.selectOption('#scenario', id);
      else await page.click('#choices button[value="' + id + '"]');
      await page.waitForSelector('#run:enabled');
      assert.equal(await page.inputValue('#scenario'),id);
      assert.equal(await page.locator('#percent').innerText(), id === 'interrupted' ? '50%' : '100%');
      assert.equal(await page.locator('#download').isVisible(), !['interrupted','truncated'].includes(id));
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true);
      if (id === 'interrupted') {
        assert.equal(await page.locator('#results').isVisible(),false);
        await page.click('#run');
        assert.equal(await page.inputValue('#scenario'),'copy');
        continue;
      }
      assert.equal(await page.locator('.record').count(), ['append','changed'].includes(id) ? 2 : 1);
      if (id === 'append' || id === 'repeat') {
        assert.match(await page.innerText('#recordings'),/Seen before/);
        assert.match(await page.textContent('#reuse'), /independent proof/);
      }
      if (id === 'changed') assert.doesNotMatch(await page.innerText('#recordings'),/Seen before/);
      if (id === 'truncated') assert.match(await page.innerText('#recordings'),/End missing/);
      if (id === 'append') {
        await page.locator('.record summary').first().click();
        assert.match(await page.locator('.record[open]').innerText(),/12,000 samples/);
        await page.evaluate(() => scrollTo(0,0));
        await page.screenshot({path:'bin/demo-'+width+'.png',fullPage:true});
      }
      if (!mobile && (id === 'append' || id === 'copy')) {
        const pending = page.waitForEvent('download');
        await page.click('#download');
        const out = 'bin/qa/'+id+'.bbl';
        await (await pending).saveAs(out);
        const size = await page.evaluate(id => logfalconReady.then(api => api.run(id).bytes),id);
        assert.equal(fs.statSync(out).size, size);
      }
    }
    // Switch mid-animation. Only the latest scenario should publish a result.
    await page.emulateMedia({reducedMotion:'no-preference'});
    await page.evaluate(() => {
      for (const id of ['append','interrupted']) {
        const field = document.getElementById('scenario');
        field.value = id;
        field.dispatchEvent(new Event('change'));
      }
    });
    await page.waitForSelector('#run:enabled');
    assert.equal(await page.innerText('#percent'),'50%');
    assert.equal(await page.locator('#download').isVisible(),false);
    assert.deepEqual(errors,[]);
    console.log(width + 'px: scenarios, interruption, retry, layout, offline checks passed');
  } catch(e) {
    console.error(errors, (await page.innerText('body')).slice(0,850));
    throw e;
  } finally {
    await context.close();
  }
}
(async () => {
  fs.mkdirSync('bin/qa',{recursive:true});
  const browser = await chromium.launch({headless:true});
  try {
    await test(browser,1280,900);
    await test(browser,390,844);
    await test(browser,320,680);
  } finally {
    await browser.close();
  }
})().catch(e => {console.error(e);process.exitCode=1;});
