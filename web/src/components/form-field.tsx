import { Field } from '@base-ui/react/field'
import { cn } from 'cn'

// Base UI's Field parts with shadcn's field styling. Field.Root ties the label, the description and the error
// to the control (aria-labelledby, aria-describedby) and marks it invalid, which shadcn's own Field does not
// do. shadcn's Input is Base UI's Input, which joins the nearest Field by itself.

function FormField({ className, ...props }: Field.Root.Props) {
  return <Field.Root data-slot="field" className={cn('group/field flex w-full flex-col gap-2', className)} {...props} />
}

function FormLabel({ className, ...props }: Field.Label.Props) {
  return (
    <Field.Label
      data-slot="field-label"
      className={cn('w-fit text-sm leading-snug font-medium select-none group-data-[invalid]/field:text-destructive', className)}
      {...props}
    />
  )
}

function FormDescription({ className, ...props }: Field.Description.Props) {
  return (
    <Field.Description data-slot="field-description" className={cn('text-sm leading-normal text-muted-foreground', className)} {...props} />
  )
}

function FormError({ className, ...props }: Field.Error.Props) {
  return <Field.Error data-slot="field-error" className={cn('text-sm text-destructive', className)} {...props} />
}

export { FormDescription, FormError, FormField, FormLabel }
