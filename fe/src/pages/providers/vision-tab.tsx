import { zodResolver } from '@hookform/resolvers/zod'
import { useForm } from 'react-hook-form'
import { toast } from 'sonner'
import { z } from 'zod'
import { isApiError } from '@/api/client'
import { type Vision, useSetVision, useVision } from '@/api/routing'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import {
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import { Textarea } from '@/components/ui/textarea'
import { InlineError } from './inline-error'
import { visionStrings as s } from './strings'

const splitIds = (v: string) =>
  v
    .split('\n')
    .map((l) => l.trim())
    .filter((l) => l !== '')

const schema = z.object({
  model: z
    .string()
    .trim()
    .refine((v) => v === '' || /^[^/\s]+\/\S+$/.test(v), { message: s.modelInvalid }),
  noVision: z
    .string()
    .refine(
      (v) => {
        const ids = splitIds(v)
        return ids.length <= 100 && ids.every((i) => !/\s/.test(i))
      },
      { message: s.noVisionInvalid },
    ),
})

type Values = z.infer<typeof schema>

const toValues = (v: Vision): Values => ({
  model: v.model,
  noVision: v.noVision.join('\n'),
})

export function VisionTab() {
  const query = useVision()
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
  return <VisionForm vision={query.data} />
}

function VisionForm({ vision }: { vision: Vision }) {
  const save = useSetVision()
  const {
    register,
    handleSubmit,
    setError,
    reset,
    formState: { errors },
  } = useForm<Values>({
    resolver: zodResolver(schema),
    defaultValues: toValues(vision),
  })

  const onSubmit = (v: Values) =>
    save.mutate(
      { model: v.model, noVision: splitIds(v.noVision) },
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
        <Field data-invalid={errors.model ? true : undefined}>
          <FieldLabel htmlFor="vision-model">{s.modelLabel}</FieldLabel>
          <Input
            id="vision-model"
            placeholder={s.modelPlaceholder}
            autoComplete="off"
            className="font-mono text-xs"
            aria-invalid={errors.model ? true : undefined}
            {...register('model')}
          />
          <FieldDescription>{s.modelHint}</FieldDescription>
          {errors.model ? <FieldError errors={[errors.model]} /> : null}
        </Field>
        <Field data-invalid={errors.noVision ? true : undefined}>
          <FieldLabel htmlFor="vision-novision">{s.noVisionLabel}</FieldLabel>
          <Textarea
            id="vision-novision"
            rows={6}
            className="font-mono text-xs"
            aria-invalid={errors.noVision ? true : undefined}
            {...register('noVision')}
          />
          <FieldDescription>{s.noVisionHint}</FieldDescription>
          {errors.noVision ? <FieldError errors={[errors.noVision]} /> : null}
        </Field>
      </FieldGroup>
      <p className="text-sm text-muted-foreground">{s.limits}</p>

      {errors.root?.message ? (
        <Alert variant="destructive">
          <AlertDescription>{errors.root.message}</AlertDescription>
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
