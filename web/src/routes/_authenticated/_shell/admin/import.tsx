import { useMutation, useQueryClient } from '@tanstack/react-query'
import { createFileRoute, Link } from '@tanstack/react-router'
import { CircleAlertIcon, DownloadIcon, TriangleAlertIcon, UploadIcon } from 'lucide-react'
import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { getListDepartmentsQueryKey } from '@/api/gen/departments/departments.ts'
import type { PeopleImportPreviewOutput, PeopleImportResultOutput } from '@/api/gen/model'
import { getListPeopleQueryKey, importPeople, previewPeopleImport } from '@/api/gen/people/people.ts'
import { Button, buttonVariants } from '@/components/ui/button'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { errorMessage } from '@/lib/errors'
import { actionText, excelDelimiter, importColumns, issueMessage, maxFileLength } from '@/lib/people-import'
import { problemCode } from '@/lib/people'
import { pageTitle } from '@/lib/title'

export const Route = createFileRoute('/_authenticated/_shell/admin/import')({
  head: pageTitle('peopleImport.title'),
  component: ImportPage,
})

// The most people one import may have, as the server allows.
const maxRows = 2000

// Imports people from a CSV file in two steps: the server checks the file and says what importing it would do,
// row by row, changing nothing; then the admin imports exactly that, or nothing if people changed meanwhile.
function ImportPage() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [file, setFile] = useState<{ name: string; size: number } | null>(null)
  const [csv, setCsv] = useState('')
  const [fileProblem, setFileProblem] = useState<string | null>(null)
  const [planChanged, setPlanChanged] = useState(false)
  const [result, setResult] = useState<PeopleImportResultOutput | null>(null)
  const resultHeading = useRef<HTMLHeadingElement>(null)

  const preview = useMutation({ mutationFn: (text: string) => previewPeopleImport({ csv: text }) })
  const apply = useMutation({
    mutationFn: (plan: PeopleImportPreviewOutput) => importPeople({ csv, planHash: plan.planHash }),
    onSuccess: async (imported) => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: getListPeopleQueryKey() }),
        queryClient.invalidateQueries({ queryKey: getListDepartmentsQueryKey() }),
      ])
      setResult(imported)
    },
    onError: (error) => {
      // People changed since the preview: show a fresh one, which the admin checks before importing.
      if (problemCode(error) === 'plan-changed') {
        setPlanChanged(true)
        preview.mutate(csv)
      }
    },
  })

  useEffect(() => {
    if (result) resultHeading.current?.focus()
  }, [result])

  const choose = async (chosen: File) => {
    setResult(null)
    setPlanChanged(false)
    setFileProblem(null)
    preview.reset()
    apply.reset()
    setFile({ name: chosen.name, size: chosen.size })
    if (chosen.size > maxFileLength) {
      setFileProblem(t('peopleImport.tooLarge'))
      return
    }
    try {
      // Read as UTF-8: bytes in another encoding become U+FFFD, which the server reports with the line.
      const text = await chosen.text()
      setCsv(text)
      preview.mutate(text)
    } catch {
      setFileProblem(t('peopleImport.unreadableFile'))
    }
  }

  const startOver = () => {
    setResult(null)
    setFile(null)
    setCsv('')
    preview.reset()
    apply.reset()
  }

  if (result) {
    return (
      <div className="flex max-w-3xl flex-col gap-3">
        <h1 ref={resultHeading} tabIndex={-1} className="text-lg font-semibold">
          {t('peopleImport.doneTitle')}
        </h1>
        <p className="text-sm">{t('peopleImport.done', result)}</p>
        <div className="flex flex-wrap gap-3">
          <Link to="/people" className={buttonVariants()}>
            {t('peopleImport.seePeople')}
          </Link>
          <Button variant="outline" onClick={startOver}>
            {t('peopleImport.another')}
          </Button>
        </div>
      </div>
    )
  }

  return (
    <div className="flex max-w-4xl flex-col gap-6">
      <div className="flex flex-col gap-1">
        <h1 className="text-lg font-semibold">{t('peopleImport.title')}</h1>
        <p className="text-sm text-muted-foreground">{t('peopleImport.description')}</p>
      </div>

      <section aria-labelledby="how-heading" className="flex flex-col gap-2 text-sm">
        <h2 id="how-heading" className="text-base font-medium">
          {t('peopleImport.howTitle')}
        </h2>
        <ul className="ml-5 list-disc space-y-1 text-muted-foreground">
          <li>{t('peopleImport.how.match')}</li>
          <li>{t('peopleImport.how.columns')}</li>
          <li>{t('peopleImport.how.others')}</li>
          <li>{t('peopleImport.how.managers')}</li>
        </ul>
        <p className="text-muted-foreground">
          {t('peopleImport.columns', { required: importColumns.slice(0, 2).join(', '), optional: importColumns.slice(2).join(', ') })}
        </p>
        <p className="flex flex-wrap items-center gap-x-1">
          <DownloadIcon aria-hidden className="size-4" />
          {t('peopleImport.template')}:
          <TemplateLink delimiter={excelDelimiter()} />
          <span aria-hidden>·</span>
          <TemplateLink delimiter={excelDelimiter() === 'comma' ? 'semicolon' : 'comma'} />
        </p>
      </section>

      <FileDrop file={file} onChoose={(chosen) => void choose(chosen)} />

      <div aria-live="polite" className="flex flex-col gap-4">
        {fileProblem && <Problems title={t('peopleImport.fileProblems')} messages={[fileProblem]} />}
        {preview.isPending && <p className="text-sm text-muted-foreground">{t('peopleImport.checking')}</p>}
        {preview.isError && <Problems title={t('peopleImport.fileProblems')} messages={[errorMessage(t, preview.error)]} />}
        {planChanged && preview.isSuccess && <p className="text-sm text-warning-subtle-foreground">{t('peopleImport.planChanged')}</p>}
      </div>

      {preview.isSuccess && (
        <Preview
          plan={preview.data}
          applying={apply.isPending}
          applyError={apply.isError && problemCode(apply.error) !== 'plan-changed' ? errorMessage(t, apply.error) : null}
          onApply={() => {
            setPlanChanged(false)
            apply.mutate(preview.data)
          }}
        />
      )}
    </div>
  )
}

function TemplateLink({ delimiter }: { delimiter: 'comma' | 'semicolon' }) {
  const { t } = useTranslation()
  return (
    <a href={`/api/people/import/template?delimiter=${delimiter}`} download className="text-link underline-offset-4 hover:underline">
      {delimiter === 'comma' ? t('peopleImport.templateComma') : t('peopleImport.templateSemicolon')}
    </a>
  )
}

// A drop area around the browser's own file input, which stays in the page for keyboards, screen readers and voice
// control, as GOV.UK's file upload does; it is hidden with opacity, not display, which would make it unreachable.
function FileDrop({ file, onChoose }: { file: { name: string; size: number } | null; onChoose: (file: File) => void }) {
  const { t } = useTranslation()
  const inputId = useId()
  const nameId = useId()
  const hintId = useId()
  const [dragging, setDragging] = useState(false)

  // A file dropped beside the area would otherwise open in the browser, leaving the app.
  useEffect(() => {
    const keep = (event: DragEvent) => event.preventDefault()
    window.addEventListener('dragover', keep)
    window.addEventListener('drop', keep)
    return () => {
      window.removeEventListener('dragover', keep)
      window.removeEventListener('drop', keep)
    }
  }, [])

  return (
    <div className="flex flex-col gap-2">
      {/* Dropping a file is a shortcut for the mouse; the file input inside is how everyone else chooses one. */}
      {/* oxlint-disable-next-line jsx-a11y/no-noninteractive-element-interactions */}
      <label
        htmlFor={inputId}
        data-dragging={dragging || undefined}
        onDragOver={(event) => {
          event.preventDefault()
          setDragging(true)
        }}
        onDragLeave={() => setDragging(false)}
        onDrop={(event) => {
          event.preventDefault()
          setDragging(false)
          const dropped = event.dataTransfer.files[0]
          if (dropped) onChoose(dropped)
        }}
        className="relative flex cursor-pointer flex-col items-center gap-2 rounded-lg border border-dashed p-6 text-center text-sm transition-colors hover:bg-muted/50 has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-ring data-[dragging]:border-primary data-[dragging]:bg-muted"
      >
        <UploadIcon aria-hidden className="size-5 text-muted-foreground" />
        <span id={nameId} className="font-medium text-link">
          {t('peopleImport.choose')}
        </span>
        <span id={hintId} className="text-muted-foreground">
          {t('peopleImport.dropHint', { count: maxRows })}
        </span>
        <input
          id={inputId}
          type="file"
          accept=".csv,text/csv"
          // Named by the action alone; the hint is its description, so it is read once.
          aria-labelledby={nameId}
          aria-describedby={hintId}
          className="absolute inset-0 cursor-pointer opacity-0"
          onChange={(event) => {
            const chosen = event.target.files?.[0]
            // The same file chosen again after fixing it must be read again.
            event.target.value = ''
            if (chosen) onChoose(chosen)
          }}
        />
      </label>
      <p role="status" className="text-sm text-muted-foreground">
        {file ? t('peopleImport.chosen', { name: file.name, size: Math.max(1, Math.round(file.size / 1024)) }) : t('peopleImport.noFile')}
      </p>
    </div>
  )
}

function Problems({ title, messages }: { title: string; messages: string[] }) {
  return (
    <div role="alert" className="flex flex-col gap-1 rounded-lg border border-destructive/40 p-3 text-sm">
      <p className="flex items-center gap-2 font-medium text-destructive">
        <CircleAlertIcon aria-hidden className="size-4" />
        {title}
      </p>
      <ul className="ml-6 list-disc space-y-1">
        {messages.map((message) => (
          <li key={message}>{message}</li>
        ))}
      </ul>
    </div>
  )
}

function Preview({
  plan,
  applying,
  applyError,
  onApply,
}: {
  plan: PeopleImportPreviewOutput
  applying: boolean
  applyError: string | null
  onApply: () => void
}) {
  const { t } = useTranslation()
  const [onlyProblems, setOnlyProblems] = useState(false)
  const onlyId = useId()
  const applyHintId = useId()

  if (plan.problems.length > 0) {
    return <Problems title={t('peopleImport.fileProblems')} messages={plan.problems.map((issue) => issueMessage(t, issue))} />
  }

  const { create, update, unchanged, errors } = plan.summary
  const changing = create + update
  const rows = onlyProblems ? plan.rows.filter((row) => row.problems.length > 0 || row.warnings.length > 0) : plan.rows
  const blocked = errors > 0 || changing === 0

  return (
    <section aria-labelledby="preview-heading" className="flex flex-col gap-4">
      <h2 id="preview-heading" className="text-base font-medium">
        {t('peopleImport.summary', { rows: plan.rows.length, create, update, unchanged, errors })}
      </h2>

      {plan.warnings.length > 0 && (
        <div className="flex flex-col gap-1 text-sm">
          <p className="font-medium">{t('peopleImport.fileWarnings')}</p>
          <ul className="ml-5 list-disc text-muted-foreground">
            {plan.warnings.map((issue) => (
              <li key={issue.code}>{issueMessage(t, issue)}</li>
            ))}
          </ul>
        </div>
      )}

      <div className="flex flex-wrap items-center justify-between gap-3">
        <label htmlFor={onlyId} className="flex items-center gap-2 text-sm">
          <input id={onlyId} type="checkbox" checked={onlyProblems} onChange={(event) => setOnlyProblems(event.target.checked)} className="size-4 accent-primary" />
          {t('peopleImport.onlyProblems')}
        </label>
        <div className="flex flex-col items-end gap-1">
          <Button onClick={onApply} disabled={blocked || applying} focusableWhenDisabled aria-describedby={blocked ? applyHintId : undefined}>
            {t('peopleImport.apply', { count: changing })}
          </Button>
          {blocked && (
            <p id={applyHintId} className="text-sm text-muted-foreground">
              {errors > 0 ? t('peopleImport.fixFirst') : t('peopleImport.nothingToApply')}
            </p>
          )}
        </div>
      </div>
      {applyError && (
        <p role="alert" className="text-sm text-destructive">
          {applyError}
        </p>
      )}

      <Table>
        <caption className="sr-only">{t('peopleImport.rowsCaption')}</caption>
        <TableHeader>
          <TableRow>
            <TableHead scope="col" className="w-16">
              {t('peopleImport.line')}
            </TableHead>
            <TableHead scope="col">{t('peopleImport.person')}</TableHead>
            <TableHead scope="col">{t('peopleImport.result')}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {rows.map((row) => (
            <TableRow key={row.line}>
              <th scope="row" className="p-2 text-left align-top font-normal text-muted-foreground tabular-nums">
                {row.line}
              </th>
              <TableCell className="align-top">
                <div className="flex flex-col">
                  <span className="font-medium">{row.name || t('people.none')}</span>
                  <span className="text-xs text-muted-foreground">{row.email || t('people.none')}</span>
                </div>
              </TableCell>
              <TableCell className="align-top whitespace-normal">
                <div className="flex flex-col gap-1">
                  <span className={row.action === 'error' ? 'font-medium text-destructive' : undefined}>{actionText(t, row)}</span>
                  {row.action === 'update' && (
                    <ul className="text-xs text-muted-foreground">
                      {row.changes.map((change) => (
                        <li key={change.field}>
                          {t(`peopleImport.fields.${change.field}`)}: {change.from || t('people.none')} → {change.to || t('people.none')}
                        </li>
                      ))}
                    </ul>
                  )}
                  {row.problems.map((issue) => (
                    <span key={`${issue.code}-${issue.field ?? ''}`} className="flex items-start gap-1.5 text-destructive">
                      <CircleAlertIcon aria-hidden className="mt-0.5 size-3.5 shrink-0" />
                      {issueMessage(t, issue)}
                    </span>
                  ))}
                  {row.warnings.map((issue) => (
                    <span key={`${issue.code}-${issue.value ?? ''}`} className="flex items-start gap-1.5 text-warning-subtle-foreground">
                      <TriangleAlertIcon aria-hidden className="mt-0.5 size-3.5 shrink-0" />
                      {issueMessage(t, issue)}
                    </span>
                  ))}
                </div>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </section>
  )
}
