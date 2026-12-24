import { readFileSync } from 'node:fs'
import assert from 'node:assert/strict'

const [suite, file] = process.argv.slice(2)
const report = JSON.parse(readFileSync(file === '-' ? 0 : file, 'utf8'))
if (suite === 'vitest') {
  assert.ok(report.success && report.numPassedTests > 0, 'Vitest 未通过或没有运行用例')
  assert.equal(report.numPassedTests, report.numTotalTests, 'Vitest 有跳过或未完成的用例')
  for (const name of ['chatSafety', 'useSSEChat', 'governance', 'staffWorkflow']) {
    assert.ok(report.testResults.some(test =>
      test.name.replaceAll('\\', '/').endsWith('/' + name + '.test.ts') &&
      test.assertionResults.some(item => item.status === 'passed')
    ), '缺少必测文件 ' + name)
  }
  console.log('Vitest 通过', report.numPassedTests, '项')
} else {
  assert.equal(suite, 'playwright')
  const { expected, unexpected, skipped, flaky } = report.stats
  assert.ok(expected > 0 && !report.errors.length, 'Playwright 未完成')
  assert.equal(unexpected + skipped + flaky, 0, 'Playwright 有失败、跳过或重试的用例')
  const required = {
    'chat-safety.spec.ts': ['emergency', 'interrupted', 'verified', 'stale'],
    'auth.spec.ts': ['auth-patient', 'auth-staff', 'auth-wrong', 'auth-empty', 'auth-register', 'auth-logout'],
    'patient-pages.spec.ts': ['patient-home', 'patient-depts', 'patient-anon', 'patient-send', 'patient-list', 'patient-detail', 'patient-profile', 'patient-history', 'patient-followup', 'patient-about'],
    'staff-pages.spec.ts': [
      'staff-retry', 'staff-filter', 'staff-dept', 'staff-events',
      'staff-home', 'staff-draft', 'staff-review', 'staff-submit', 'staff-permission', 'staff-crisis', 'staff-logout',
    ],
  }
  const specs = suite => [...suite.specs, ...((suite.suites ?? []).flatMap(specs))]
  for (const [file, tags] of Object.entries(required)) {
    const suite = report.suites.find(item => item.file.endsWith(file))
    for (const tag of tags) {
      assert.ok(suite && specs(suite).some(spec => spec.tags.includes(tag) && spec.tests.some(test =>
        test.expectedStatus === 'passed' && test.results[0]?.status === 'passed'
      )), '缺少手机端必测用例 ' + tag)
    }
  }
}
