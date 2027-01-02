// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The flows of an app, and one of them: the page of a rule (views/rule.tsx) with its steps, its versions and its runs.
import { use } from 'react'
import { Link } from '../components/link'
import { Button } from '../components/ui/button'
import { createOf } from '../logic/approvals'
import { ProblemPanel } from '../components/problem'
import { Rows } from '../components/rows'
import { t } from '../i18n'
import { titleOfRule } from '../logic/facts'
import { MeContext } from '../logic/actors'
import { clip, isTold, textOf } from '../logic/fields'
import { calledStart } from '../logic/flow-words'
import { useLoad } from '../logic/load'
import type { Doc, Hypermedia } from '../sdk'
import { useLocation } from '../router'
import { FlowEdit } from './flow-edit'
import { RunsOf } from './flow-run'
import { New, type NewProps } from './record-form'
import { Loading, Page, RuleView, type ViewProps } from './rule'

const readFlows = async (hm: Hypermedia, path: string, signal: AbortSignal) => hm.list(`${path}?limit=200`, { pages: 10, signal })

/** What a list says of a flow: what it is for, and what starts it. */
function aboutOf(flow: Doc): string {
  const starts = textOf(flow, 'active_version_id') === '' ? t(isTold(flow, 'active_version_id') ? 'flow.none' : 'rule.unsure') : textOf(flow, 'schedule_started_at') !== '' ? t('flow.starts-by-clock') : calledStart(textOf(flow, 'trigger_type'))
  return [clip(textOf(flow, 'description')), `${starts.replace(/\.$/, '')}.`].filter((part) => part !== '').join(' ')
}

export function FlowsView({ plural, title }: { plural: string; title: string }) {
  const loaded = useLoad(`/${plural}`, readFlows)
  const items = loaded.state === 'ready' ? loaded.data.items : []
  return (
    <Page name={title} about={t('flow.about-all')} buttons={loaded.state === 'ready' && createOf(loaded.data.controls) !== undefined && <Button asChild><Link to={`/${plural}/new`}>{t('review.new-flow')}</Link></Button>}>
      {loaded.state === 'loading' && <Loading />}
      {loaded.state === 'failed' && <ProblemPanel problem={loaded.problem} />}
      {loaded.state === 'ready' && items.length === 0 && <p className="text-sm text-muted-foreground">{t('flow.no-flows')}</p>}
      {items.length > 0 && <Rows label={title} rows={items.map((flow) => ({ id: textOf(flow, 'id'), to: `/flows/${textOf(flow, 'id')}`, title: titleOfRule(flow), about: <bdi>{aboutOf(flow)}</bdi> })).toSorted((a, b) => a.title.localeCompare(b.title))} />}
      {loaded.state === 'ready' && loaded.data.more !== undefined && <p className="text-sm text-muted-foreground">{t('approval.more')}</p>}
    </Page>
  )
}

/** A new flow has no version yet, so none is asked for that would be in force. */
const LATER = ['active_version_id']
export const NewFlow = (of: NewProps) => <New {...of} without={LATER} />

/** A new version of the flow that the address names, which is built on its page; with none, the form of a version. */
export function NewFlowVersion(of: NewProps) {
  const query = new URLSearchParams(useLocation().split('?')[1])
  const [flow, from] = [query.get('flow_id') ?? '', query.get('from') ?? '']
  return /^[\w-]+$/.test(flow) ? <FlowEdit key={`${flow} ${from}`} flow={flow} from={from} /> : <New {...of} one={t('flow.a-version')} />
}

export function FlowView(props: ViewProps) {
  const { lists } = use(MeContext)
  const may = lists.has('/flow_runs')
  return (
    <RuleView {...props}>
      {may && (
        <section aria-label={t('flow.runs')} className="flex flex-col gap-4">
          <RunsOf flow={props.id} />
        </section>
      )}
    </RuleView>
  )
}
