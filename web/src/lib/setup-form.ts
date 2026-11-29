import { z } from 'zod'
import { Setup, setupEmailMax } from '@/api/gen/model'

// The setup page's fields with the contract's rules, after trimming spaces as the server does. The token is
// not a field: it comes from the link.
export const SetupForm = z.object({
  organizationName: z.string().trim().pipe(Setup.shape.organizationName),
  name: z.string().trim().pipe(Setup.shape.name),
  // Zod's default email pattern accepts ASCII only; the server also accepts addresses such as
  // željko@example.hr or ana@localhost, so the form must too.
  email: z.string().trim().pipe(z.email({ pattern: z.regexes.unicodeEmail }).max(setupEmailMax)),
})
