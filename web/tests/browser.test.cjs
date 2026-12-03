const { test, before, after } = require('node:test');
const assert = require('node:assert/strict');
const { chromium, expect } = require('@playwright/test');
const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const repo = path.resolve(__dirname, '../..');
let browser, fixtures;

before(async () => {
  fixtures = fs.mkdtempSync(path.join(os.tmpdir(), 'heimdallr-editors-'));
  execFileSync('go', ['run', './web/tests/fixtures.go', fixtures], { cwd: repo, stdio: 'inherit' });
  browser = await chromium.launch({ headless: true, executablePath: process.env.CHROMIUM_PATH || undefined });
});
after(async () => {
  await browser?.close();
  if (fixtures) fs.rmSync(fixtures, { recursive: true, force: true });
});

async function open(name, options = {}) {
  const page = await browser.newPage();
  const errors = [], requests = [], submissions = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.route('**/*', async route => {
    const req = route.request(), url = new URL(req.url());
    requests.push(url.pathname);
    if (url.origin !== 'http://editor.test') return route.fulfill({
      contentType:'text/css', headers:{'access-control-allow-origin':'*'},
      body:process.env.PICO_CSS ? fs.readFileSync(process.env.PICO_CSS) : '',
    });
    if (url.pathname.endsWith('/components.mjs') && options.failBundle) return route.abort();
    if (url.pathname.startsWith('/static/')) {
      const filename = path.join(repo, 'web', url.pathname);
      return route.fulfill({ contentType:filename.endsWith('.css') ? 'text/css' : 'text/javascript', body:fs.readFileSync(filename) });
    }
    if (req.method() === 'POST') {
      const form = new URLSearchParams(req.postData());
      // Match Go's form lookup, which reads the first value for each key.
      const body = Object.fromEntries(Array.from(form.keys(), key => [key, form.get(key)]));
      submissions.push({ path:url.pathname, body });
      if (url.pathname.endsWith('/preview')) return route.fulfill({ contentType:'text/html', body:'<p>Publish check complete</p>' });
      if (url.pathname.endsWith('/load')) return route.fulfill({ json:options.v1
        ? {is_v2:false, channel_id:'123', message_id:'456', content:'Legacy content'}
        : { is_v2:true, channel_id:'123', message_id:'456', components:[{type:10,content:'Loaded message',id:19}] } });
      if (url.pathname.endsWith('/settings/gatekeep') && options.gatekeepResponses?.length) {
        const fragment = options.gatekeepResponses.shift();
        return route.fulfill({ contentType:'text/html', body:fs.readFileSync(path.join(fixtures, fragment+'.html')) });
      }
      if (url.pathname.includes('/settings/')) return route.fulfill({ contentType:'text/html', body:fs.readFileSync(path.join(fixtures,url.pathname.endsWith('/birthday') ? 'birthday-fragment.html' : 'settings-fragment.html')) });
      if (url.pathname.endsWith('/send') || url.pathname.endsWith('/edit')) return route.fulfill({contentType:'text/html', body:'Sent'});
      return route.fulfill({ json:{version:3} });
    }
    return route.fulfill({ contentType:'text/html', body:fs.readFileSync(path.join(fixtures, name+'.html')) });
  });
  await page.goto('http://editor.test/'+name);
  return { page, errors, requests, submissions };
}

async function ready(page, count) {
  await expect(page.locator('[data-component-editor][data-editor-state="ready"]')).toHaveCount(count);
}

test('post editing, stable message reorder and save preserve explicit JSON', async () => {
  const {page, errors, requests, submissions} = await open('post');
  try {
    await ready(page, 2);
    const cards = page.locator('.post-message');
    await cards.nth(0).locator('textarea').fill('Edited first message');
    await expect(page.getByRole('button', {name:'Publish / Update on Discord'})).toBeDisabled();
    await cards.nth(1).getByRole('button', {name:'Move message up'}).click();
    await expect(cards.nth(0).locator('textarea')).toHaveValue('Second message');
    await expect(cards.nth(1).locator('textarea')).toHaveValue('Edited first message');
    await page.getByRole('button', {name:'Save',exact:true}).click();
    await expect(page.getByText('Saved.', {exact:true})).toBeVisible();
    const save = submissions.find(req => req.path === '/guild/1/posts/1');
    assert.deepEqual(JSON.parse(save.body.components_json), {version:1,messages:[{components:[{type:10,content:'Second message'}]},{components:[{type:10,content:'Edited first message',id:15}]}]});
    await expect(page.getByRole('button', {name:'Publish / Update on Discord'})).toBeEnabled();
    await page.getByRole('button', {name:'Add message',exact:true}).click();
    await ready(page,3);
    await cards.nth(2).getByRole('button', {name:'Remove',exact:true}).click();
    await ready(page,2);
    assert.equal(requests.filter(x=>x.endsWith('/components.mjs')).length,1);
    assert.deepEqual(errors,[]);
  } finally { await page.close(); }
});

test('settings synchronize hidden inputs and dirty state through an HTMX replacement', async () => {
  const {page,errors,submissions} = await open('settings');
  try {
    await ready(page,4);
    const gate = page.locator('#gatekeep');
    const unsaved = gate.getByRole('status').filter({hasText:'Unsaved changes'});
    assert.equal(await gate.locator('discord-message-editor').first().evaluate(el=>el.form), null);
    await gate.locator('discord-message-editor').first().locator('textarea').fill('Updated {{user}}');
    await expect(unsaved).toBeVisible();
    await gate.locator('discord-message-editor').first().locator('textarea').fill('Hello {{user}}');
    await expect(unsaved).toBeHidden();
    await gate.locator('discord-message-editor').first().locator('textarea').fill('Updated {{user}}');
    await gate.getByRole('button', {name:'Save',exact:true}).click();
    await expect.poll(()=>submissions.filter(x=>x.path.endsWith('/gatekeep')).length).toBe(1);
    assert.deepEqual(JSON.parse(submissions.find(x=>x.path.endsWith('/gatekeep')).body.approved_message_v2_json),[{type:10,content:'Updated {{user}}',id:17}]);
    await ready(page,4);
    await expect(gate.locator('discord-message-editor').first().locator('textarea')).toHaveValue('Hello {{user}}');
    await gate.locator('discord-message-editor').first().locator('textarea').fill('Edited after swap');
    await expect(unsaved).toBeVisible();
    // A loaded, invalid empty Lit draft must not block its V2-off form either.
    await page.locator('#birthday').getByRole('button',{name:'Save',exact:true}).click();
    await expect.poll(()=>submissions.filter(x=>x.path.endsWith('/birthday')).length).toBe(1);
    assert.deepEqual(errors,[]);
  } finally {await page.close();}
});

test('Conditional rule templates and an empty V2 notice submit together', async () => {
  const {page, errors, submissions} = await open('settings');
  try {
    await ready(page,4);
    const gate = page.locator('#gatekeep');
    await gate.getByLabel('Admission method').selectOption('conditional');
    await expect(gate.getByText(/Use template placeholders in both notices/)).toBeVisible();
    await expect(gate.getByText('{{User.Mention}}, your join request for {{Server.Name}} is awaiting review.', {exact:true})).toBeVisible();
    await expect(gate.getByText('Welcome to {{Server.Name}}, {{User.Mention}}!', {exact:true})).toBeVisible();
    const placeholderHelp = gate.locator('details:visible').filter({has:page.getByText('Available template placeholders', {exact:true})});
    await placeholderHelp.locator('summary').click();
    await expect(placeholderHelp.getByText('{{User.Mention}}', {exact:true})).toBeVisible();
    await expect(placeholderHelp.getByText('{{Server.Name}}', {exact:true})).toBeVisible();
    await expect(gate.getByText(/Any match sends the member to review/)).toBeVisible();
    const ruleTemplate = gate.getByLabel('Rule template');
    await ruleTemplate.selectOption('Exclude name pattern');
    await expect(gate.getByLabel('Regex pattern to exclude')).toBeVisible();
    await ruleTemplate.selectOption('Exclude exact name');
    await gate.getByLabel('Exact name to exclude').fill('text "with" quotes and $&');
    await gate.getByRole('button', {name:'Insert template'}).click();
    const expression = gate.getByLabel('Expr expression');
    await expect(expression).toHaveValue(/^none\(/);
    assert.ok((await expression.inputValue()).includes(JSON.stringify('text "with" quotes and $&')));
    await expression.fill('!member.did_rejoin || member.account_age_days > 30');
    const notices = gate.getByRole('switch', {name:'Use V2 components'});
    await notices.first().check();
    await gate.getByRole('switch', {name:'Alert moderators about failed kick-history or infraction-score rules'}).check();
    const attribution = gate.getByRole('switch', {name:'Include approver in approval notices'});
    await expect(attribution).toBeChecked();
    await attribution.uncheck();
    await gate.getByRole('button', {name:'Save', exact:true}).last().click();
    await expect.poll(() => submissions.length).toBe(1);
    const { body } = submissions[0];
    assert.equal(body.method, 'conditional');
    assert.deepEqual(JSON.parse(body.conditional_rules), [
      {name:'Exclude exact name',expression:'!member.did_rejoin || member.account_age_days > 30',enabled:true},
    ]);
    assert.equal(body.pending_notice_v2, 'true');
    assert.deepEqual(JSON.parse(body.pending_notice_v2_json), []);
    assert.equal(body.alert_on_private_rule_failure, 'true');
    assert.equal(body.show_approval_attribution, 'false');
    assert.equal(body.approved_message_v2_json, undefined);
    assert.deepEqual(errors, []);
  } finally { await page.close(); }
});

test('invalid V2 settings drafts cannot submit until corrected', async () => {
  const {page,submissions,errors} = await open('settings');
  try {
    await ready(page,4);
    const gate = page.locator('#gatekeep');
    const content = gate.locator('discord-message-editor').first().locator('textarea');
    await content.fill('');
    await gate.getByRole('button',{name:'Save',exact:true}).click();
    assert.equal(submissions.filter(x=>x.path.endsWith('/gatekeep')).length,0);
    await content.fill('Corrected message');
    await gate.getByRole('button',{name:'Save',exact:true}).click();
    await expect.poll(()=>submissions.filter(x=>x.path.endsWith('/gatekeep')).length).toBe(1);
    assert.deepEqual(errors,[]);
  } finally {await page.close();}
});

test('Gatekeep validation feedback stays in view when saving rules', async () => {
  const {page, errors, submissions} = await open('settings', {
    gatekeepResponses: ['gatekeep-error-fragment', 'gatekeep-saved-fragment'],
  });
  try {
    const gate = page.locator('#gatekeep');
    const save = gate.getByRole('button', {name:'Save', exact:true}).last();
    await gate.getByLabel('Admission method').selectOption('conditional');
    await gate.getByRole('button', {name:'Add blank rule'}).click();
    await gate.getByLabel('Name', {exact:true}).fill('Required role');
    const expression = gate.getByLabel('Expr expression');
    await expression.fill('has_role(123)');
    await save.click();
    const alert = gate.getByRole('alert');
    await expect(alert).toContainText('Required role');
    await expect(alert).toBeInViewport();
    await expect(alert).toBeFocused();
    await expect(alert).toContainText('Changes not saved.');
    await expect(expression).toHaveValue('has_role(123)');

    await expression.fill('has_role("123")');
    await save.click();
    await expect(gate.getByText('Saved', {exact:true}).last()).toBeVisible();
    await expect(alert).toHaveCount(0);
    assert.deepEqual(submissions.map(({body}) => JSON.parse(body.conditional_rules)[0].expression), ['has_role(123)', 'has_role("123")']);
    assert.deepEqual(errors, []);
  } finally { await page.close(); }
});

test('Save below the rules submits the whole Gatekeep form and keeps feedback nearby', async () => {
  const {page, errors, submissions} = await open('settings', {
    gatekeepResponses: ['gatekeep-rules-error-fragment', 'gatekeep-saved-fragment'],
  });
  try {
    const gate = page.locator('#gatekeep');
    await expect(gate.getByRole('button', {name:'Save', exact:true})).toHaveCount(1);
    await gate.getByLabel('Admission method').selectOption('conditional');
    const actions = gate.locator('#gatekeep-rule-actions');
    const save = actions.getByRole('button', {name:'Save', exact:true});
    await expect(save).toBeVisible();
    await expect(gate.getByRole('button', {name:'Save', exact:true})).toHaveCount(2);
    await gate.getByRole('button', {name:'Add blank rule'}).click();
    await gate.getByLabel('Name', {exact:true}).fill('Required role');
    const expression = gate.getByLabel('Expr expression');
    await expression.fill('has_role(123)');
    await gate.locator('textarea[name="pending_notice"]').fill('Awaiting review.');
    await save.click();

    const alert = actions.getByRole('alert');
    await expect(alert).toContainText('Changes not saved.');
    await expect(alert).toBeInViewport();
    await expect(alert).toBeFocused();
    const alertBounds = await alert.boundingBox();
    const saveBounds = await save.boundingBox();
    assert.ok(alertBounds.y + alertBounds.height <= saveBounds.y, 'Validation feedback should be above Save');
    assert.equal(submissions[0].body.save_from, 'rules');
    assert.equal(submissions[0].body.pending_notice, 'Awaiting review.');
    await expect(expression).toHaveValue('has_role(123)');

    await expression.fill('has_role("123")');
    await save.click();
    await expect(actions.getByText('Saved', {exact:true})).toBeVisible();
    await expect(alert).toHaveCount(0);
    assert.equal(submissions.length, 2);
    assert.equal(JSON.parse(submissions[1].body.conditional_rules)[0].expression, 'has_role("123")');
    assert.deepEqual(errors, []);
  } finally { await page.close(); }
});

test('failed bundle blocks V2 saves but does not block V2-off settings', async () => {
  const {page,submissions,errors} = await open('settings',{failBundle:true});
  try {
    await expect(page.locator('[data-editor-state="error"]')).toHaveCount(4);
    await expect(page.locator('#birthday [x-bind\\:data-editor-enabled]')).toHaveAttribute('data-editor-enabled','false');
    await page.locator('#gatekeep').getByRole('button',{name:'Save',exact:true}).click();
    assert.equal(submissions.length,0);
    await page.locator('#birthday').getByRole('button',{name:'Save',exact:true}).click();
    await expect.poll(()=>submissions.length).toBe(1);
    assert.match(submissions[0].path,/birthday$/);
    assert.deepEqual(errors,[]);
  } finally {await page.close();}
});

test('sandbox loads and edits V2 JSON without losing component IDs', async () => {
  const {page,submissions,errors} = await open('sandbox');
  try {
    await ready(page,1);
    await page.getByPlaceholder('https://discord.com/channels/.../.../...').fill('https://discord.com/channels/1/123/456');
    await page.getByRole('button',{name:'Load',exact:true}).click();
    await expect(page.locator('discord-message-editor textarea')).toHaveValue('Loaded message');
    await page.locator('discord-message-editor textarea').fill('Sandbox edit');
    await page.getByRole('button',{name:'Update Message',exact:true}).click();
    await expect.poll(()=>submissions.filter(x=>x.path.endsWith('/edit')).length).toBe(1);
    const body=submissions.find(x=>x.path.endsWith('/edit')).body;
    assert.equal(body.message_id,'456');
    assert.deepEqual(JSON.parse(body.components_json),[{type:10,content:'Sandbox edit',id:19}]);
    assert.deepEqual(errors,[]);
  } finally {await page.close();}
});

test('V1 sandbox editing still works when the V2 bundle fails', async () => {
  const {page,submissions,errors} = await open('sandbox',{failBundle:true,v1:true});
  try {
    await expect(page.locator('[data-editor-state="error"]')).toHaveCount(1);
    await page.getByPlaceholder('https://discord.com/channels/.../.../...').fill('https://discord.com/channels/1/123/456');
    await page.getByRole('button',{name:'Load',exact:true}).click();
    await expect(page.getByPlaceholder('Message content')).toHaveValue('Legacy content');
    await page.getByPlaceholder('Message content').fill('Legacy edit');
    await page.getByRole('button',{name:'Update Message',exact:true}).click();
    await expect.poll(()=>submissions.filter(x=>x.path.endsWith('/edit')).length).toBe(1);
    assert.equal(submissions.find(x=>x.path.endsWith('/edit')).body.content,'Legacy edit');
    assert.equal(submissions.find(x=>x.path.endsWith('/edit')).body.is_v2,'false');
    assert.deepEqual(errors,[]);
  } finally {await page.close();}
});

test('message editor and actions fit a narrow viewport', async () => {
  const {page,errors} = await open('post');
  try {
    await page.setViewportSize({width:390,height:844});
    await ready(page,2);
    if (process.env.EDITOR_SCREENSHOT) await page.screenshot({path:process.env.EDITOR_SCREENSHOT,fullPage:true});
    const layout = await page.evaluate(() => {
      const overflowing = [];
      const inspect = root => {
        for (const el of root.querySelectorAll('*')) {
          if (el.getBoundingClientRect().right > window.innerWidth) overflowing.push(el.tagName + '.' + el.className);
          if (el.shadowRoot) inspect(el.shadowRoot);
        }
      };
      // Scope to the changed editor layout. The CDN stylesheet is mocked in
      // offline tests, so unrelated site navigation has browser default CSS.
      const workspace = document.querySelector('.message-workspace');
      inspect(workspace);
      return { right:workspace.getBoundingClientRect().right, viewport:window.innerWidth, overflowing };
    });
    assert.ok(layout.right <= layout.viewport && layout.overflowing.length === 0,JSON.stringify(layout));
    await expect(page.getByRole('button',{name:'Add message',exact:true})).toBeVisible();
    assert.deepEqual(errors,[]);
  } finally {await page.close();}
});
