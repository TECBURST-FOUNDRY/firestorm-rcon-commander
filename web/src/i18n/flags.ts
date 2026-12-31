// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// The flags of the languages, imported one by one so the build emits only these files (flag-icons, MIT; see THIRD_PARTY_LICENSES.md).
import gb from 'flag-icons/flags/4x3/gb.svg'
import de from 'flag-icons/flags/4x3/de.svg'
import fr from 'flag-icons/flags/4x3/fr.svg'
import it from 'flag-icons/flags/4x3/it.svg'
import es from 'flag-icons/flags/4x3/es.svg'
import br from 'flag-icons/flags/4x3/br.svg'
import ru from 'flag-icons/flags/4x3/ru.svg'
import pl from 'flag-icons/flags/4x3/pl.svg'
import tr from 'flag-icons/flags/4x3/tr.svg'
import jp from 'flag-icons/flags/4x3/jp.svg'
import kr from 'flag-icons/flags/4x3/kr.svg'
import cn from 'flag-icons/flags/4x3/cn.svg'
import inFlag from 'flag-icons/flags/4x3/in.svg'
import arab from 'flag-icons/flags/4x3/arab.svg' // the Arab League: the language belongs to no single country

/** Flag image URL by the `flag` id in languages.json. */
export const FLAG_URLS: Record<string, string> = { gb, de, fr, it, es, br, ru, pl, tr, jp, kr, cn, in: inFlag, arab }
