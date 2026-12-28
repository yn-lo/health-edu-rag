import { test, expect, injectAuth, ACCOUNTS } from './helpers'

const staff = '/api/staff/config/home-questions'
const publicPath = '/api/public/home-questions'
const list = [
  { text: '第一条', icon: 'calendar', enabled: true },
  { text: '第二条', icon: 'report', enabled: true },
  { text: '第三条', icon: 'heart', enabled: true },
]
const config = { items: list, inherited: false, updated_at: '2026-01-01T10:00:00Z' }

test('全院编辑支持排序、停用、删除、新增、图标选择，切换科室前提示未保存', async ({ page }) => {
  await injectAuth(page, ACCOUNTS.admin)
  await page.setViewportSize({ width: 320, height: 640 })
  await page.route('**' + staff, route => route.fulfill({ json: config }))
  await page.route('**' + staff + '?*', route => route.fulfill({ json: { ...config, inherited: true } }))
  await page.goto('/staff/profile/config')
  await page.getByRole('link', { name: '首页推荐问题' }).click()
  const scope = page.getByLabel('设置范围')
  await expect(scope).toHaveValue('')
  await expect(page.getByText('添加问题')).toHaveCount(0)
  await page.getByLabel('上移问题 2').click()
  await expect(page.getByLabel('问题 1 内容')).toHaveValue('第二条')
  await page.locator('article label').first().click()
  await page.getByLabel('删除问题 3').click()
  await page.getByText('添加问题').click()
  await expect(page.getByRole('button', { name: '保存', exact: true })).toBeDisabled()
  await page.getByLabel('问题 3 内容').fill(' 第一条 ')
  await expect(page.getByRole('alert')).toHaveText('问题内容不能重复')
  await page.getByLabel('问题 3 内容').fill('新问题')
  await page.getByRole('group', { name: '问题 3 图标' }).getByText('用药').click()
  await scope.selectOption('2')
  await page.getByText('继续编辑').click()
  await expect(scope).toHaveValue('')
  await expect(page.getByLabel('问题 3 内容')).toHaveValue('新问题')
  const put = page.waitForRequest(req => req.method() === 'PUT' && req.url().endsWith(staff))
  await page.getByRole('button', { name: '保存', exact: true }).click()
  await page.getByText('确认保存').click()
  expect((await put).postDataJSON()).toEqual({ items: [
    { ...list[1], enabled: false }, list[0], { text: '新问题', icon: 'pill', enabled: true },
  ] })
  await expect(page.getByText('推荐问题已保存')).toBeVisible()
  await scope.selectOption('2')
  await expect(page.getByText('全院推荐问题')).toBeVisible()
  await expect(page.getByText('第二条')).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(320)
})

test('科室管理员只编辑本科室，可以关闭全部并恢复继承', async ({ page }) => {
  await injectAuth(page, ACCOUNTS.dept_admin)
  const path = staff + '?department_id=1'
  const writes: unknown[] = []
  await page.route('**' + path, route => {
    const req = route.request()
    const data = req.method() === 'PUT' ? req.postDataJSON() : { inherit: true }
    if (req.method() === 'PUT') writes.push(data)
    return route.fulfill({ json: { ...config, inherited: !!data.inherit, items: data.items ?? list } })
  })
  await page.goto('/staff/profile/config/home-questions')
  await expect(page.getByText('全科医学科')).toBeVisible()
  await expect(page.locator('select')).toHaveCount(0)
  const toggle = page.getByText('使用全院设置')
  await toggle.click()
  for (let i = list.length; i > 0; i--) await page.getByLabel('删除问题 ' + i).click()
  await page.getByRole('button', { name: '保存', exact: true }).click()
  await page.getByText('确认保存').click()
  await expect(page.getByRole('button', { name: '保存', exact: true })).toBeDisabled()
  await toggle.click()
  await page.getByRole('button', { name: '保存', exact: true }).click()
  await page.getByText('确认保存').click()
  await expect(page.getByText('全院推荐问题')).toBeVisible()
  expect(writes).toEqual([{ items: [] }, { inherit: true }])
})

test('患者切换科室后忽略旧响应，加载失败可重试，点击只填入草稿', async ({ page }) => {
  let release!: () => void
  const slow = new Promise<void>(resolve => { release = resolve })
  const first = publicPath + '?department_id=1'
  const second = publicPath + '?department_id=2'
  await page.route('**' + first, async route => {
    await slow
    await route.fulfill({ json: [list[0]] })
  })
  await page.route('**' + second, route => route.fulfill({ json: [list[1]] }))
  await page.route('**' + second, route => route.fulfill({ status: 400 }), { times: 1 })
  const firstRequest = page.waitForRequest('**' + first)
  await page.goto('/chat?department=1')
  await firstRequest
  await page.getByLabel('选择科室').click()
  await page.getByText('心血管内科').click()
  await page.getByText('推荐问题加载失败，点击重试').click()
  await expect(page.getByText('第二条')).toBeVisible()
  const stale = page.waitForResponse('**' + first)
  release()
  await (await stale).finished()
  await page.getByText('第二条').click()
  await expect(page.getByLabel('输入健康问题', { exact: true })).toHaveValue('第二条')
  await expect(page).toHaveURL(/\/chat\?department=2$/)
  await page.route('**' + first, route => route.fulfill({ json: [] }))
  const empty = page.waitForResponse('**' + first)
  await page.getByLabel('选择科室').click()
  await page.getByText('全科医学科').click()
  await empty
  const draft = page.getByLabel('输入健康问题', { exact: true })
  await expect(draft).toHaveValue('第二条')
  await draft.fill('')
  await expect(page.locator('.care-examples')).toHaveCount(0)
  await expect(draft).toBeEnabled()
})
