import { readFileSync } from 'node:fs'
import assert from 'node:assert/strict'

const [suite, file] = process.argv.slice(2)
const report = JSON.parse(readFileSync(file === '-' ? 0 : file, 'utf8'))
if (suite === 'vitest') {
  assert.ok(report.success && report.numPassedTests > 0, 'Vitest 未通过或没有运行用例')
  assert.equal(report.numPassedTests, report.numTotalTests, 'Vitest 有跳过或未完成的用例')
  for (const name of ['chatSafety', 'useSSEChat', 'governance']) {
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
  const safety = report.suites.find(item => item.file.endsWith('chat-safety.spec.ts'))
  for (const tag of ['emergency', 'interrupted', 'verified']) {
    assert.ok(safety?.specs.some(spec => spec.tags.includes(tag) && spec.tests.some(test =>
      test.expectedStatus === 'passed' && test.results[0]?.status === 'passed'
    )), '缺少手机端安全用例 ' + tag)
  }
}
