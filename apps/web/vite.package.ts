import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import tailwind from '@tailwindcss/vite'

// Publish the same components as the official shell. The consumer owns the
// Vue runtime, router and Pinia. The SDK entry has no dependency on Vue.
export default defineConfig(({ mode }) => {
  const sdk = mode === 'sdk'
  return {
    base: './',
    publicDir: false,
    plugins: sdk ? [] : [vue(), tailwind()],
    resolve: { dedupe: ['vue', 'vee-validate', 'pinia', 'vue-router', 'markstream-vue'] },
    build: {
      lib: {
        entry: sdk ? {
          index: '../../packages/sdk/src/index.ts',
          client: '../../packages/sdk/src/client.gen.ts',
          transport: '../../packages/sdk/src/client/index.ts',
          colada: '../../packages/sdk/src/@pinia/colada.gen.ts',
        } : { index: 'src/index.ts', styles: 'src/styles.ts' },
        formats: ['es'],
        fileName: (_, name) => `${name}.js`,
        cssFileName: 'style',
      },
      rolldownOptions: {
        external: sdk ? ['@pinia/colada'] : ['vue', 'vue-router', 'vue-i18n', 'pinia', '@pinia/colada', /^@astral\/sdk(?:\/|$)/],
      },
    },
  }
})
