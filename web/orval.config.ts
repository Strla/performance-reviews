import { defineConfig } from 'orval'

export default defineConfig({
  api: {
    input: { target: '../api/openapi.yaml' },
    output: {
      client: 'react-query',
      httpClient: 'fetch',
      mode: 'tags-split',
      target: './src/api/gen/endpoints.ts',
      schemas: { path: './src/api/gen/model', type: 'zod' },
      tsconfig: './tsconfig.app.json',
      packageJson: './package.json',
      clean: true,
      formatter: 'prettier',
      override: {
        query: { version: 5 },
        fetch: {
          forceSuccessResponse: true,
          runtimeValidation: true,
          includeHttpResponseReturnType: false,
        },
        zod: { version: 4 },
      },
    },
  },
})
