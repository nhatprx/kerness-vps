import { useState } from 'react'
import { goTo, placeOf, PROJECT_NAME } from '../app/routes.ts'
import { api } from '../lib.ts'
import type { FunctionConfig, FunctionInstance, FunctionList, Schedule } from '../types.ts'
import { LabelledField } from '../ui/LabelledField.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction } from '../ui/useAction.ts'
import { CodeFields, cleanSchedules, limitsText, newCode, readLimits, RunLimitFields, ScheduleFields, sourceOf, typedLimits, USUAL_LIMITS, wrongWithCode, wrongWithSchedules } from './FunctionForms.tsx'
import { FunctionKeyModal } from './FunctionParts.tsx'
import { Advanced, BAD_NAME, createFunction, Form, Group, Hint, isAboutName, nameFor } from './NewInstanceParts.tsx'
import { freeName } from './ProjectForms.tsx'
import { useVariables, VariableRows } from './Variables.tsx'

/** Makes a function. `taken` are the names of all instances, and `memoryGB` is what all functions of the person may use together. */
export function NewFunction({ taken, memoryGB }: { taken: string[]; memoryGB: number | undefined }) {
  const [name, setName] = useState('')
  /** Nobody has typed one, so it follows the repository. */
  const [isNameOurs, setIsNameOurs] = useState(true)
  const [nameError, setNameError] = useState('')
  const [code, setCode] = useState(newCode)
  const [limits, setLimits] = useState(() => typedLimits(USUAL_LIMITS))
  const [schedules, setSchedules] = useState<Schedule[]>([])
  const variables = useVariables()
  const [withKey, setWithKey] = useState<FunctionInstance | null>(null)
  const { isPending, run } = useAction()
  const toast = useToast()
  const open = (tab = 'deployments') => goTo(placeOf({ kind: 'function', name }, tab))

  const create = () => {
    const env = variables.read()
    const problem = !PROJECT_NAME.test(name) ? BAD_NAME : taken.includes(name) ? `The name ${name} is taken. ${freeName(name, taken)} is free.` : ''
    setNameError(problem)
    if (problem) return
    const wrong = wrongWithCode(code) || wrongWithSchedules(schedules) || (env ? '' : 'Two variables have the same name.')
    if (wrong) return toast(wrong, true)
    const config: FunctionConfig = { ...sourceOf(code), ...readLimits(limits), schedules: cleanSchedules(schedules) }
    void run(async () => {
      try { await createFunction({ name, config }) } catch (e) {
        if (!isAboutName(e)) throw e
        return setNameError(e.message)
      }
      // From here on the function is there, so this form cannot make it again.
      if (env && Object.keys(env).length > 0) {
        try { await api(`/functions/${name}/env`, 'PUT', { env }) } catch (e) {
          toast(`${name} is there, but its variables are not saved: ${(e as Error).message}`, true)
          return open('variables')
        }
      }
      if (!config.private || config.via) return open()
      const made = (await api<FunctionList>('/functions').catch(() => null))?.functions.find(one => one.name === name)
      if (made?.key) setWithKey(made)
      else open()
    })
  }

  return (
    <>
      <Form title="Function" button={isPending ? 'Creating…' : 'Deploy'} isPending={isPending || withKey !== null} onSubmit={create}>
        <LabelledField label="Name" hint="It is also the first part of the address." error={nameError || undefined} placeholder="hello" required maxLength={30} autoComplete="off" autoCapitalize="none" spellCheck={false}
          value={name} onChange={e => { setName(e.target.value); setIsNameOurs(false); setNameError('') }} />
        <CodeFields value={code} onChange={next => {
          setCode(next)
          if (isNameOurs && !next.isTyped) setName(nameFor(next.source.repository, taken))
        }} />
        <Group title="Schedules">
          <ScheduleFields value={schedules} onChange={setSchedules} />
          <Hint>With a schedule, the VPS calls the function by itself, also while it is private.</Hint>
        </Group>
        <Group title="Variables">
          <VariableRows variables={variables} placeholder="API_KEY" />
          <Hint>Nobody can read the values in the dashboard again. The code of the function can.</Hint>
        </Group>
        <Advanced summary={limitsText(readLimits(limits))}><RunLimitFields value={limits} memoryGB={memoryGB} onChange={setLimits} /></Advanced>
        <Hint>The function stays private until you publish it.</Hint>
      </Form>
      {withKey && <FunctionKeyModal fn={withKey} onReload={async () => {}} onClose={() => open()} />}
    </>
  )
}
