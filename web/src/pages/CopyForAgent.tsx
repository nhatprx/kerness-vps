import { Bot } from 'lucide-react'
import { Button } from '../ui/Button.tsx'
import { useCopy } from '../ui/useAction.ts'

/** What an AI coding agent needs to begin. It never has the key: that would end up in chats and files. */
export const textForAgent = (address: string, project?: string) => `Deploy this repository to my Kerness VPS at ${address}.

Your key is in the environment variable KERNESS_KEY. If it is not set, stop and ask me to set it. I must not paste it here. Never print it, and never write it into a file or a commit.

First read the guide:

export KERNESS_URL=${address}
printf 'header = "Authorization: Bearer %s"\\n' "$KERNESS_KEY" | curl -fsS --config - "$KERNESS_URL/agents.md"

${project ? `Use the instance "${project}".` : 'Look which instances there are, and ask me before you make a new one.'} Follow the deployment to its end, and fix what goes wrong. You cannot put it on the internet: tell me when it runs and at which port, and I press Publish.
`

/** Copies the text for an agent. With `project` it is about this instance. */
export function CopyForAgent({ project }: { project?: string }) {
  const copy = useCopy()
  return <Button onClick={() => copy(textForAgent(location.origin, project))}><Bot aria-hidden size={16} />Copy for your agent</Button>
}
