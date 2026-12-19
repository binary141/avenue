/// <reference types="vite/client" />

interface ImportMetaEnv {
  /** Release version set from the Docker build arg; undefined under `npm run dev`. */
  readonly VITE_APP_VERSION?: string
}
