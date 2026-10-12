import { zodResolver } from '@hookform/resolvers/zod'
import { CheckIcon, ChevronsUpDownIcon } from 'lucide-react'
import { useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import { toast } from 'sonner'
import { z } from 'zod'
import { isApiError } from '@/api/client'
import { useModelIds } from '@/api/keys'
import { type Routing, useRouting, useSetRouting } from '@/api/routing'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
} from '@/components/ui/field'
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from '@/components/ui/command'
import { Input } from '@/components/ui/input'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import { InlineError } from './inline-error'
import { routingStrings as s } from './strings'

const classes = ['background', 'think', 'longContext', 'webSearch', 'image'] as const

// An empty value clears the class; otherwise it must be provider/model.
const model = z
  .string()
  .trim()
  .refine((v) => v === '' || /^[^/\s]+\/\S+$/.test(v), { message: s.modelInvalid })

const schema = z.object({
  background: model,
  think: model,
  longContext: model,
  webSearch: model,
  image: model,
  longContextThreshold: z
    .string()
    .trim()
    .refine((v) => /^\d+$/.test(v) && Number(v) >= 1, {
      message: s.thresholdInvalid,
    }),
})

type Values = z.infer<typeof schema>

const toValues = (r: Routing): Values => ({
  background: r.background,
  think: r.think,
  longContext: r.longContext,
  webSearch: r.webSearch,
  image: r.image,
  longContextThreshold: String(r.longContextThreshold),
})

export function RoutingTab() {
  const query = useRouting()
  if (query.isPending) {
    return (
      <div role="status" aria-label={s.loading} className="flex flex-col gap-3">
        <Skeleton className="h-9" />
        <Skeleton className="h-9" />
        <Skeleton className="h-9" />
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
  return <RoutingForm routing={query.data} />
}

function RoutingForm({ routing }: { routing: Routing }) {
  const save = useSetRouting()
  const {
    register,
    control,
    handleSubmit,
    setError,
    reset,
    formState: { errors },
  } = useForm<Values>({
    resolver: zodResolver(schema),
    defaultValues: toValues(routing),
  })
  const serverError = errors.root?.message

  const onSubmit = (v: Values) =>
    save.mutate(
      {
        background: v.background,
        think: v.think,
        longContext: v.longContext,
        webSearch: v.webSearch,
        image: v.image,
        longContextThreshold: Number(v.longContextThreshold),
      },
      {
        onSuccess: (data) => {
          reset(toValues(data))
          toast.success(s.saved)
        },
        onError: (e) =>
          setError('root', {
            message: isApiError(e) && e.status === 400 ? s.rejected : s.failed,
          }),
      },
    )

  return (
    <form onSubmit={handleSubmit(onSubmit)} noValidate className="flex max-w-xl flex-col gap-6">
      <p className="text-sm text-muted-foreground">{s.intro}</p>
      <FieldGroup>
        {classes.map((c) => (
          <Field key={c} data-invalid={errors[c] ? true : undefined}>
            <FieldLabel htmlFor={`route-${c}`}>{s.rows[c].label}</FieldLabel>
            <Controller
              control={control}
              name={c}
              render={({ field }) => (
                <ModelCombobox
                  id={`route-${c}`}
                  value={field.value}
                  invalid={errors[c] ? true : undefined}
                  onChange={field.onChange}
                />
              )}
            />
            <FieldDescription>{s.rows[c].hint}</FieldDescription>
            {errors[c] ? <FieldError errors={[errors[c]]} /> : null}
          </Field>
        ))}
        <Field data-invalid={errors.longContextThreshold ? true : undefined}>
          <FieldLabel htmlFor="route-threshold">{s.thresholdLabel}</FieldLabel>
          <Input
            id="route-threshold"
            type="number"
            inputMode="numeric"
            min={1}
            className="tabular-nums sm:w-40"
            aria-invalid={errors.longContextThreshold ? true : undefined}
            {...register('longContextThreshold')}
          />
          <FieldDescription>{s.thresholdHint}</FieldDescription>
          {errors.longContextThreshold ? (
            <FieldError errors={[errors.longContextThreshold]} />
          ) : null}
        </Field>
      </FieldGroup>

      {serverError ? (
        <Alert variant="destructive">
          <AlertDescription>{serverError}</AlertDescription>
        </Alert>
      ) : null}

      <div>
        <Button type="submit" disabled={save.isPending}>
          {save.isPending ? <Spinner aria-hidden="true" /> : null}
          {s.save}
        </Button>
      </div>
    </form>
  )
}

interface ModelComboboxProps {
  id: string
  value: string
  invalid?: boolean
  onChange: (v: string) => void
}

// ModelCombobox picks a model from the gateway list, clears the row, or accepts a
// typed provider/model the list does not know yet; the form schema checks its shape.
function ModelCombobox({ id, value, invalid, onChange }: ModelComboboxProps) {
  const models = useModelIds()
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const typed = query.trim()
  const listed = models.data ?? []
  const choose = (v: string) => {
    onChange(v)
    setOpen(false)
    setQuery('')
  }
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <Button
          id={id}
          type="button"
          variant="outline"
          role="combobox"
          aria-expanded={open}
          aria-invalid={invalid}
          className="w-full justify-between font-mono text-xs font-normal"
        >
          <span className="truncate">{value === '' ? s.empty : value}</span>
          <ChevronsUpDownIcon aria-hidden="true" className="opacity-50" />
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-(--radix-popover-trigger-width) p-0">
        <Command>
          <CommandInput
            value={query}
            onValueChange={setQuery}
            placeholder={s.searchPlaceholder}
          />
          <CommandList>
            <CommandEmpty>{s.noMatch}</CommandEmpty>
            <CommandGroup>
              <CommandItem value="__empty__" onSelect={() => choose('')}>
                {s.empty}
                {value === '' ? <CheckIcon className="ml-auto" /> : null}
              </CommandItem>
              {listed.map((m) => (
                <CommandItem
                  key={m}
                  value={m}
                  onSelect={() => choose(m)}
                  className="font-mono text-xs"
                >
                  {m}
                  {value === m ? <CheckIcon className="ml-auto" /> : null}
                </CommandItem>
              ))}
            </CommandGroup>
            {typed !== '' && !listed.includes(typed) ? (
              <CommandGroup forceMount>
                <CommandItem
                  forceMount
                  value={`__typed__${typed}`}
                  onSelect={() => choose(typed)}
                  className="font-mono text-xs"
                >
                  {s.useTyped(typed)}
                </CommandItem>
              </CommandGroup>
            ) : null}
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  )
}
