// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { defineAsyncComponent, type Component } from 'vue'
import { isChunkError, recoverInBrowser } from './staleBuild'

/** A view that loads when it is first shown. When its file of the build is gone (the panel was updated while this tab stayed open) the page is loaded anew onto the address it is at, which the person's click already moved to. */
export const lazyView = (loader: () => Promise<{ default: Component }>) =>
  defineAsyncComponent({
    loader,
    onError(error, _retry, fail) {
      if (isChunkError(error)) void recoverInBrowser(location.pathname + location.search + location.hash)
      fail()
    },
  })
