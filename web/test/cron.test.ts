import { expect, test } from 'vitest'
import { describeCron, isZone, lookAtCron, USUAL_SCHEDULES } from '../src/pages/cron.ts'

test('a cron line in words', () => {
  const said: [string, string][] = [
    ['* * * * *', 'Every minute'], ['*/5 * * * *', 'Every 5 minutes'], ['0 * * * *', 'Every hour at minute 0'], ['30 */6 * * *', 'Every 6 hours at minute 30'],
    ['0 3 * * *', 'At 03:00, every day'], ['5 8,20 * * *', 'At 08:05 and 20:05, every day'], ['0 8 * * 1-5', 'At 08:00, Monday to Friday'], ['0 8 * * mon,WED', 'At 08:00, Monday and Wednesday'],
    ['0 0 1 * *', 'At 00:00, on day 1 of the month'], ['0 0 1 jan,jul *', 'At 00:00, on day 1 of the month, in January and July'],
    ['*/15 9-17 * * *', 'Every 15 minutes, in the hours 09 to 17'], ['10,40 * * * *', 'At minute 10 and 40 of every hour'],
    // 7 is Sunday too, and both kinds of days together mean either of them.
    ['0 9 * * 7', 'At 09:00, Sunday'], ['0 9 * * 5-7', 'At 09:00, Sunday, Friday and Saturday'], ['0 9 13 * 5', 'At 09:00, on day 13 of the month, and also each Friday'],
    // Not every 7 minutes: it starts again with each hour.
    ['*/7 * * * *', 'At minute 0, 7, 14, 21, 28, 35, 42, 49 and 56 of every hour'], ['  0   3 * * * ', 'At 03:00, every day'],
  ]
  for (const [cron, text] of said) expect(describeCron(cron), cron).toBe(text)
})

test('a line that is not right says which part', () => {
  const wrong: [string, RegExp][] = [
    ['', /five parts/], ['* * * *', /five parts/], ['* * * * * *', /five parts/], ['60 * * * *', /^"60" is no minute$/], ['0 24 * * *', /no hour/], ['0 0 0 * *', /day of the month/], ['0 0 * 13 *', /no month/], ['0 0 * * 8', /day of the week/],
    ['0 9-5 * * *', /no hour/], ['*/0 * * * *', /no minute/], ['1,,2 * * * *', /no minute/], ['1-2-3 * * * *', /no minute/], ['1/2/3 * * * *', /no minute/], ['-5 * * * *', /no minute/], ['x * * * *', /no minute/],
  ]
  for (const [cron, error] of wrong) expect(lookAtCron(cron).error, cron).toMatch(error)
})

test('what is offered is right, and so are time zones', () => {
  for (const { value } of USUAL_SCHEDULES) expect(lookAtCron(value).error, value).toBe('')
  expect(['UTC', 'Europe/Berlin', 'Mars/Base', ''].map(isZone)).toEqual([true, true, false, false])
})
