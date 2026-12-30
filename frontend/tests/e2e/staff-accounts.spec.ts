import { ACCOUNTS, expect, injectAuth, test } from './helpers'

const accounts = '/staff/profile/config/accounts'

test('科室管理员仅能创建普通账号，查看兼任人员时不提供越权操作', async ({ page }) => {
  await injectAuth(page, ACCOUNTS.dept_admin)
  await page.goto(accounts)
  await page.getByRole('button', { name: '新增' }).tap()
  const editor = page.getByRole('dialog', { name: '新建账户' })
  await expect(editor.locator('[aria-pressed]')).toHaveText(['医生', '护士', '患者'])
  await editor.getByRole('button', { name: '取消' }).tap()
  await expect(page.getByLabel('启用账号 nurse_liu')).toBeEnabled()
  await expect(page.getByLabel('启用账号 patient_li')).toBeDisabled()
  await page.getByRole('searchbox').fill('patient_li')
  await expect(page.getByRole('article')).toHaveCount(1)
  await page.getByRole('button', { name: /patient_li/ }).tap()
  await expect(page.getByRole('heading', { name: 'patient_li' })).toBeVisible()
  await expect(page.getByLabel('启用账号')).toBeDisabled()
  await expect(page.getByRole('button', { name: /修改|删除账户|重置/ })).toHaveCount(0)
  await page.getByRole('button', { name: '返回' }).tap()
  await expect(page.getByRole('searchbox')).toHaveValue('patient_li')
  await expect(page.getByRole('article')).toHaveCount(1)
})

test('新建账户时科室加载失败，恢复网络后可在弹窗内重试并保留输入', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 568 })
  await injectAuth(page, ACCOUNTS.admin)
  const departments = '**/api/staff/base/departments'
  await page.route(departments, route => route.abort('internetdisconnected'))
  await page.goto(accounts)
  await page.getByRole('button', { name: '新增' }).tap()
  const editor = page.getByRole('dialog', { name: '新建账户' })
  await editor.getByLabel('用户名').fill('test_123')
  const retry = editor.getByRole('button', { name: /科室加载失败/ })
  await expect(retry).toBeVisible()
  const overlap = await retry.evaluate(el => {
    const footer = el.closest('[role="dialog"]')!.querySelector('.staff-commit')!
    return el.getBoundingClientRect().bottom - footer.getBoundingClientRect().top
  })
  expect(overlap).toBeLessThanOrEqual(0)
  await page.unroute(departments)
  await retry.tap()
  await editor.getByLabel('所属科室').selectOption({ label: '全科医学科' })
  await expect(editor.getByLabel('用户名')).toHaveValue('test_123')
})

test('超管从搜索结果进入新账号，刷新后可删除并查看恢复入口', async ({ page }) => {
  await injectAuth(page, ACCOUNTS.admin)
  await page.goto(accounts)
  const username = 'e2e_patient_' + Date.now()
  await page.getByRole('button', { name: '新增' }).tap()
  const editor = page.getByRole('dialog', { name: '新建账户' })
  await editor.getByLabel('用户名').fill(username)
  await editor.getByLabel('密码', { exact: true }).fill('Test1234')
  await editor.getByLabel('所属科室').selectOption({ label: '全科医学科' })
  await editor.getByRole('button', { name: '患者' }).tap()
  await editor.getByRole('button', { name: '创建' }).tap()
  await expect(editor).toBeHidden()
  await page.getByRole('searchbox').fill(username)
  const row = page.getByRole('button', { name: new RegExp(username) })
  await row.tap()
  const title = page.getByRole('heading', { name: username })
  await expect(title).toBeVisible()
  await expect(page.getByText('未绑定')).toBeVisible()
  expect(await page.evaluate(() => JSON.stringify([location.href, history.state]))).not.toContain(username)
  await page.reload()
  await expect(title).toBeVisible()
  await page.getByRole('button', { name: '删除账户' }).tap()
  await page.getByRole('button', { name: '确认', exact: true }).tap()
  await page.getByLabel('账号状态').selectOption('deleted')
  await page.getByRole('searchbox').fill(username)
  await row.tap()
  await expect(page.getByRole('button', { name: '恢复账户' })).toBeVisible()
  await expect(page.getByRole('button', { name: /修改|重置/ })).toHaveCount(0)
})

test('邀请码只接受 1 到 100 的整数，错误数量无法提交', async ({ page }) => {
  await injectAuth(page, ACCOUNTS.dept_admin)
  await page.goto('/staff/profile/config/invite-codes')
  const count = page.getByLabel('生成数量')
  const generate = page.getByRole('button', { name: '生成邀请码' })
  for (const invalid of ['', '0', '1.5', '101']) {
    await count.fill(invalid)
    await expect(generate).toBeDisabled()
    await expect(count).toHaveAttribute('aria-invalid', 'true')
  }
  for (const valid of ['1', '100']) {
    await count.fill(valid)
    await expect(generate).toBeEnabled()
    await expect(count).toHaveAttribute('aria-invalid', 'false')
  }
})
