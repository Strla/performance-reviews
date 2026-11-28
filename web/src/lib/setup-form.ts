import { z } from 'zod'
import { Setup } from '@/api/gen/model'

// The setup page's fields with the contract's rules, after trimming spaces as the server does. The token is
// not a field: it comes from the link.
export const SetupForm = z.object({
  organizationName: z.string().trim().pipe(Setup.shape.organizationName),
  name: z.string().trim().pipe(Setup.shape.name),
  email: z.string().trim().pipe(Setup.shape.email),
})
