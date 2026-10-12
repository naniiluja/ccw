import { ArrowDownIcon, ArrowUpIcon, Trash2Icon, XIcon } from 'lucide-react'
import { useState } from 'react'
import { toast } from 'sonner'
import { z } from 'zod'
import { isApiError } from '@/api/client'
import { type Fallback, useFallback, useSetFallback } from '@/api/routing'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Field, FieldError, FieldGroup, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import { InlineError } from './inline-error'
import { fallbackStrings as s } from './strings'

const maxTargets = 5
const maxSources = 100

type Chains = Fallback

// reaches reports whether following the chains from `from` arrives at `goal`.
function reaches(chains: Chains, from: string, goal: string): boolean {
  const seen = new Set<string>()
  const stack = [from]
  while (stack.length > 0) {
    const cur = stack.pop() as string
    if (cur === goal) return true
    if (seen.has(cur)) continue
    seen.add(cur)
    stack.push(...(chains[cur] ?? []))
  }
  return false
}

// closesLoop reports whether the new edge source -> target would close a cycle:
// only a path from the target back to the source matters. Loops already in the
// stored map are the server's business and must not block unrelated chains.
const closesLoop = (chains: Chains, source: string, target: string) =>
  reaches(chains, target, source)

// targetSchema validates one new target against the chains it would join.
const targetSchema = (source: string, chains: Chains) =>
  z
    .string()
    .trim()
    .regex(/^[^/\s]+\/\S+$/, s.targetInvalid)
    .superRefine((t, ctx) => {
      const chain = chains[source] ?? []
      const issue = (message: string) => ctx.addIssue({ code: 'custom', message })
      if (t === source) return issue(s.targetSelf)
      if (chain.includes(t)) return issue(s.targetDuplicate)
      if (chain.length >= maxTargets) return issue(s.targetTooMany)
      if (closesLoop(chains, source, t)) issue(s.loop)
    })

const sourceSchema = (chains: Chains) =>
  z
    .string()
    .trim()
    .regex(/^\S+$/, s.sourceInvalid)
    .superRefine((m, ctx) => {
      if (m in chains) ctx.addIssue({ code: 'custom', message: s.sourceDuplicate })
      else if (Object.keys(chains).length >= maxSources)
        ctx.addIssue({ code: 'custom', message: s.tooManySources })
    })

export function FallbackTab() {
  const query = useFallback()
  if (query.isPending) {
    return (
      <div role="status" aria-label={s.loading} className="flex flex-col gap-3">
        <Skeleton className="h-9" />
        <Skeleton className="h-24" />
      </div>
    )
  }
  if (query.isError) {
    return (
      <InlineError
        title={s.loadError}
        error={query.error}
        onRetry={() => void query.refetch()}
      />
    )
  }
  return <FallbackEditor stored={query.data} />
}

function FallbackEditor({ stored }: { stored: Fallback }) {
  const save = useSetFallback()
  const [chains, setChains] = useState<Chains>(() => structuredClone(stored))
  const [source, setSource] = useState('')
  const [sourceError, setSourceError] = useState<string>()
  const [serverError, setServerError] = useState<string>()

  const addSource = () => {
    const r = sourceSchema(chains).safeParse(source)
    if (!r.success) return setSourceError(r.error.issues[0].message)
    setChains({ ...chains, [r.data]: [] })
    setSource('')
    setSourceError(undefined)
  }

  const setChain = (m: string, targets: string[]) =>
    setChains((c) => ({ ...c, [m]: targets }))

  const removeSource = (m: string) =>
    setChains((c) => {
      const next = { ...c }
      delete next[m]
      return next
    })

  const onSave = () => {
    setServerError(undefined)
    const body: Fallback = {}
    for (const [m, ts] of Object.entries(chains)) if (ts.length > 0) body[m] = ts
    save.mutate(body, {
      onSuccess: (data) => {
        setChains(structuredClone(data))
        toast.success(s.saved)
      },
      onError: (e) =>
        setServerError(isApiError(e) && e.status === 400 ? s.rejected : s.failed),
    })
  }

  const models = Object.keys(chains)

  return (
    <div className="flex max-w-2xl flex-col gap-6">
      <p className="text-sm text-muted-foreground">{s.intro}</p>

      <Field data-invalid={sourceError ? true : undefined}>
        <FieldLabel htmlFor="fallback-source">{s.sourceLabel}</FieldLabel>
        <div className="flex gap-2">
          <Input
            id="fallback-source"
            value={source}
            placeholder={s.sourcePlaceholder}
            autoComplete="off"
            className="font-mono text-xs"
            aria-invalid={sourceError ? true : undefined}
            onChange={(e) => setSource(e.target.value)}
          />
          <Button type="button" variant="outline" onClick={addSource}>
            {s.addSource}
          </Button>
        </div>
        {sourceError ? <FieldError errors={[{ message: sourceError }]} /> : null}
      </Field>

      {models.length === 0 ? (
        <p className="text-sm text-muted-foreground">{s.empty}</p>
      ) : (
        <FieldGroup>
          {models.map((m) => (
            <ChainRow
              key={m}
              source={m}
              chains={chains}
              onChange={(ts) => setChain(m, ts)}
              onRemove={() => removeSource(m)}
            />
          ))}
        </FieldGroup>
      )}

      {serverError ? (
        <Alert variant="destructive">
          <AlertDescription>{serverError}</AlertDescription>
        </Alert>
      ) : null}

      <div>
        <Button type="button" disabled={save.isPending} onClick={onSave}>
          {save.isPending ? <Spinner aria-hidden="true" /> : null}
          {s.save}
        </Button>
      </div>
    </div>
  )
}

interface ChainRowProps {
  source: string
  chains: Chains
  onChange: (targets: string[]) => void
  onRemove: () => void
}

function ChainRow({ source, chains, onChange, onRemove }: ChainRowProps) {
  const targets = chains[source]
  const [draft, setDraft] = useState('')
  const [error, setError] = useState<string>()
  const inputId = `fallback-target-${source}`

  const add = () => {
    const r = targetSchema(source, chains).safeParse(draft)
    if (!r.success) return setError(r.error.issues[0].message)
    onChange([...targets, r.data])
    setDraft('')
    setError(undefined)
  }

  const move = (i: number, d: -1 | 1) => {
    const next = [...targets]
    ;[next[i], next[i + d]] = [next[i + d], next[i]]
    onChange(next)
  }

  return (
    <div
      role="group"
      aria-label={source}
      className="flex flex-col gap-3 rounded-lg border p-3"
    >
      <div className="flex items-center justify-between gap-2">
        <span className="font-mono text-sm font-medium break-all">{source}</span>
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          aria-label={s.removeSource(source)}
          onClick={onRemove}
        >
          <Trash2Icon />
        </Button>
      </div>
      {targets.length === 0 ? (
        <p className="text-sm text-muted-foreground">{s.noTargets}</p>
      ) : (
        <ol className="flex flex-col gap-1">
          {targets.map((t, i) => (
            <li key={t} className="flex items-center gap-2">
              <span className="w-5 text-xs text-muted-foreground tabular-nums">{i + 1}</span>
              <span className="flex-1 font-mono text-xs break-all">{t}</span>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label={s.up(t)}
                disabled={i === 0}
                onClick={() => move(i, -1)}
              >
                <ArrowUpIcon />
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label={s.down(t)}
                disabled={i === targets.length - 1}
                onClick={() => move(i, 1)}
              >
                <ArrowDownIcon />
              </Button>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label={s.remove(t)}
                onClick={() => onChange(targets.filter((x) => x !== t))}
              >
                <XIcon />
              </Button>
            </li>
          ))}
        </ol>
      )}
      <Field data-invalid={error ? true : undefined}>
        <FieldLabel htmlFor={inputId} className="sr-only">
          {s.targetLabel}
        </FieldLabel>
        <div className="flex gap-2">
          <Input
            id={inputId}
            value={draft}
            placeholder={s.targetPlaceholder}
            autoComplete="off"
            className="font-mono text-xs"
            aria-invalid={error ? true : undefined}
            onChange={(e) => setDraft(e.target.value)}
          />
          <Button type="button" variant="outline" onClick={add}>
            {s.addTarget}
          </Button>
        </div>
        {error ? <FieldError errors={[{ message: error }]} /> : null}
      </Field>
    </div>
  )
}
