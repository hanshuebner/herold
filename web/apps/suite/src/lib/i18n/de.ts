/**
 * German message catalogue. Mirrors keys from `en.ts`; missing keys
 * fall back to English at runtime.
 */
export const de = {
  // ── Mail sidebar ─────────────────────────────────────────────────────
  'sidebar.compose': 'Verfassen',
  'sidebar.inbox': 'Posteingang',
  'sidebar.snoozed': 'Zurückgestellt',
  'sidebar.important': 'Wichtig',
  'sidebar.sent': 'Gesendet',
  'sidebar.drafts': 'Entwürfe',
  'sidebar.trash': 'Papierkorb',
  'sidebar.junk': 'Spam',
  'sidebar.allMail': 'Alle Nachrichten',
  'sidebar.more': 'Mehr',
  'sidebar.labels': 'Labels',
  'sidebar.newMailbox': 'Neues Label',
  'sidebar.noCustom': 'Keine eigenen Labels.',
  'sidebar.rename': 'Umbenennen',
  'sidebar.delete': 'Löschen',
  'sidebar.chats': 'Chats',
  'sidebar.newChat': 'Neuer Chat',
  'sidebar.createFolder.title': 'Neues Label',
  'sidebar.createFolder.label': 'Labelname',
  'sidebar.createFolder.confirm': 'Erstellen',
  'sidebar.renameFolder.title': 'Label umbenennen',
  'sidebar.renameFolder.label': 'Neuer Name',
  'sidebar.renameFolder.confirm': 'Umbenennen',
  'sidebar.editFolder.title': 'Label bearbeiten',
  'sidebar.editFolder.confirm': 'Ändern',
  'sidebar.editFolder.toastChanged': 'Geändert',
  'sidebar.editFolder.toastDeleted': '"{name}" gelöscht',
  'sidebar.deleteFolder.title': 'Label "{name}" löschen?',
  'sidebar.deleteFolder.message':
    'Enthaltene Nachrichten bleiben in anderen Labels erhalten (andernfalls werden sie in den Papierkorb verschoben).',
  'sidebar.deleteFolder.confirm': 'Löschen',
  'sidebar.lists': 'Listen',

  // ── Mailinglisten-Archiv (schreibgeschützte Mitgliederansicht, REQ-MLIST-73) ──
  'archive.backToMail': 'Zurück zu Mail',
  'archive.backToList': 'Zurück',
  'archive.readOnlyNotice':
    'Schreibgeschütztes Listenarchiv. Nachrichten können hier nicht gelöscht, verschoben oder geändert werden.',
  'archive.searchPlaceholder': 'Archiv durchsuchen',
  'archive.search': 'Suchen',
  'archive.empty': 'Keine Nachrichten in diesem Archiv.',
  'archive.notFound': 'Archiv nicht gefunden.',
  'archive.selectMessage': 'Nachricht zum Lesen auswählen.',
  'archive.attachments': 'Anhänge',
  'archive.error.loadMessageFailed': 'Nachricht konnte nicht geladen werden.',

  // ── Mail list ───────────────────────────────────────────────────────
  'list.refresh': 'Aktualisieren',
  'list.emptyTrash': 'Papierkorb leeren',
  'list.loading': 'Laden...',
  // Ladezeile beim automatischen Nachladen weiterer Seiten (issue #161).
  'list.loadingMore': 'Weitere Nachrichten werden geladen...',
  // Langsam-Lade-Hinweis nach 1 s (re #30).
  'list.loadSlow': 'Entschuldigung für die Wartezeit. Möglicherweise liegt ein Systemproblem vor.',
  'list.retry': 'Erneut versuchen',
  'list.empty.inbox': 'Posteingang ist leer.',
  'list.empty.allMail': 'Keine Nachrichten.',
  'list.empty.folder': '{name} ist leer.',
  'list.couldNotLoad': '{name} konnte nicht geladen werden.',
  // Ergänzender Hinweis im Fehlerzustand (re #30).
  'list.couldNotLoad.systemHint':
    'Das könnte an einem Kapazitäts- oder Systemproblem liegen. Bitte erneut versuchen.',
  'list.dragMessageCount': '{count} Nachrichten verschieben',
  // Hinweis "Bilder werden verarbeitet" (REQ-EXTIMG-BG-30).
  'mail.list.internalizePending.tooltip':
    'Bilder werden im Hintergrund verarbeitet. Aktualisieren Sie kurz, um sie zu sehen.',
  // Banner im Konversationslesefenster (REQ-EXTIMG-BG-31).
  'mail.threadReader.internalizePending.heading': 'Bilder werden verarbeitet',
  'mail.threadReader.internalizePending.body':
    'Externe Bilder in dieser Nachricht werden noch im Hintergrund internalisiert. Sie erscheinen vorerst als Platzhalter; aktualisieren Sie kurz, um sie zu sehen.',

  // Junk-Hinweis im Konversationslesefenster (re #509): erscheint neben
  // dem Betreff, wenn die geöffnete Nachricht in einem Spam-Postfach
  // liegt, unabhängig davon, von wo aus sie geöffnet wurde.
  'mail.threadReader.junkIndicator': 'In Spam',

  // Banner für neu eingetroffene Antwort (issue #118): inline angezeigt,
  // damit der Leser nicht beim Verfassen einer eigenen Antwort von einer
  // neu eingetroffenen Nachricht überrascht wird. Bleibt sichtbar bis
  // ausdrücklich bestätigt.
  'mail.threadReader.newReply.aria': 'Hinweis auf neue Antwort',
  'mail.threadReader.newReply.one.heading': 'Neue Antwort von {sender}',
  'mail.threadReader.newReply.many.heading': '{count} neue Antworten',
  'mail.threadReader.newReply.show': 'Neue Antwort anzeigen',
  'mail.threadReader.newReply.dismiss': 'Verstanden',
  'mail.threadReader.newReply.more': '+{count} weitere',

  // ── Banner für getaggte Adressen (REQ-MAIL-12c) ──────────────────────
  // Banner über dem Nachrichtentext bietet vier Aktionen für erstmals
  // gesehene Sub-Adressen.
  'mail.taggedBanner.heading': 'Post an +{suffix}.',
  'mail.taggedBanner.lead': 'Auto-Sortierung für künftige Nachrichten einrichten?',
  'mail.taggedBanner.action.label': 'Etikett',
  'mail.taggedBanner.action.labelArchive': 'Etikett + archivieren',
  'mail.taggedBanner.action.labelArchiveRead': 'Etikett + archivieren + als gelesen markieren',
  'mail.taggedBanner.action.dismiss': 'Künftige Post an +{suffix} ignorieren',
  'mail.taggedBanner.dialog.title.label': 'Post an +{suffix} etikettieren',
  'mail.taggedBanner.dialog.title.labelArchive':
    'Post an +{suffix} etikettieren und archivieren',
  'mail.taggedBanner.dialog.title.labelArchiveRead':
    'Post an +{suffix} etikettieren, archivieren und als gelesen markieren',
  'mail.taggedBanner.dialog.confirm': 'Regel anlegen',
  'mail.taggedBanner.toast.filterCreated': 'Regel für +{suffix} angelegt',
  'mail.taggedBanner.toast.dismissed': 'Künftige Post an +{suffix} fragt nicht erneut',
  'mail.taggedBanner.toast.filterFailed': 'Regel konnte nicht angelegt werden',
  'mail.taggedBanner.toast.dismissFailed': 'Ignorier-Markierung konnte nicht gespeichert werden',

  // ── Globale Leiste ───────────────────────────────────────────────────
  'globalBar.searchPlaceholder': 'Nachrichten suchen',
  'globalBar.searchPlaceholderContacts': 'Kontakte suchen',
  'globalBar.advancedSearch': 'Erweiterte Suche',
  'globalBar.help': 'Hilfe',
  'globalBar.shortcuts': 'Tastaturkürzel',
  'globalBar.brand': 'Herold Startseite',
  'globalBar.disconnected': 'Getrennt',
  'globalBar.reconnecting': 'Verbindung wird hergestellt…',

  // ── MailView-Oberflächen (re #97) ────────────────────────────────────
  // Suchroute: Überschrift + Echo der leeren Anfrage, Zurück-Link,
  // ARIA-Bezeichnungen für Erkennungs-Strip / Verlaufs-Strip /
  // Ergebnisliste sowie den "Keine Treffer"-Zustand.
  'mail.search.heading': 'Suche:',
  'mail.search.empty': '(leer)',
  'mail.search.backToInbox': '← Zurück zum Posteingang',
  'mail.search.recognisedQueryAria': 'Erkannte Suchanfrage',
  'mail.search.recentSearchesAria': 'Letzte Suchen',
  'mail.search.resultsAria': 'Suchergebnisse',
  'mail.search.noMatches': 'Keine Treffer.',
  // Aktionsleiste / Kategorien-Tab-Streifen / Thread-Listbox sowie
  // dazugehörige Zähler-Badges.
  'mail.list.actionsAria': 'Listen-Aktionen',
  'mail.list.threadsAria': 'Konversationen in {name}',
  'mail.list.tabsAria': 'Posteingang-Kategorien',
  'mail.list.tabUnreadAria': '{count} ungelesen',
  'mail.list.tabPrimary': 'Primär',
  'mail.list.emptyTab': 'Keine Nachrichten in {name}.',
  // Steuerelemente in der Zeile: Auswahl-Checkbox, Stern-Schalter,
  // Thread-Anzahl-Badge und der inline-Anhangshinweis (Büroklammer
  // neben dem Betreff). Der Thread-Anzahl-Badge wird über .other
  // pluralisiert.
  'mail.row.selectAria': 'Nachricht auswählen',
  'mail.row.starAria': 'Markieren',
  'mail.row.unstarAria': 'Markierung aufheben',
  'mail.row.threadCountAria': '{count} Nachricht',
  'mail.row.threadCountAria.other': '{count} Nachrichten',
  // Weckzeit einer zurückgestellten Nachricht (re #471): erscheint in
  // der Datumsspalte anstelle des Eingangsdatums.
  'mail.row.snoozedUntil': 'Bis {time}',
  // Label-Route Platzhalter (Label-Ansicht-Abfragen kommen nach dem
  // Posteingang).
  'mail.label.heading': 'Label: {name}',
  'mail.label.lead': 'Die Label-Ansicht folgt nach dem Posteingang.',
  // Bestätigungsdialoge für destruktive E-Mail-Aktionen (MailView).
  'mail.emptyTrash.title': 'Papierkorb leeren?',
  'mail.emptyTrash.messageOne': '{n} Nachricht dauerhaft aus dem Papierkorb löschen. Das kann nicht rückgängig gemacht werden.',
  'mail.emptyTrash.messageMany': '{n} Nachrichten dauerhaft aus dem Papierkorb löschen. Das kann nicht rückgängig gemacht werden.',
  'mail.emptyTrash.confirm': 'Papierkorb leeren',
  // Banner für versteckte Mitglieder (re #384): Der Spam-Ausschluss der
  // Ordneransicht (re #467) kann alle Mitglieder einer Ansicht verstecken
  // (am auffälligsten bei einem Label, das auf eine Nachricht im Spam
  // angewendet wurde); diese Texte erklären den Leerzustand statt ihn
  // unerklärt zu lassen, und markieren die verlinkte Ansicht ohne den
  // Ausschluss, damit sie nicht mit der normalen Ordneransicht verwechselt
  // wird.
  'mail.hiddenJunkTrash.bannerOne': '{n} markierte Nachricht befindet sich im Spam.',
  'mail.hiddenJunkTrash.bannerMany': '{n} markierte Nachrichten befinden sich im Spam.',
  'mail.hiddenJunkTrash.show': 'Anzeigen',
  'mail.hiddenJunkTrash.viewHeader': 'Alle Nachrichten in „{name}“ werden angezeigt, einschließlich Spam und Papierkorb.',
  'mail.hiddenJunkTrash.backToFiltered': 'Zurück zu {name}',
  'mail.deleteMsg.title': 'Diese Nachricht dauerhaft löschen?',
  'mail.deleteMsg.message': 'Diese Nachricht dauerhaft löschen? Sie kann nicht wiederhergestellt werden.',
  'mail.deleteMsg.confirm': 'Dauerhaft löschen',
  'mail.deleteMsgs.titleOne': '{n} Nachricht dauerhaft löschen?',
  'mail.deleteMsgs.titleMany': '{n} Nachrichten dauerhaft löschen?',
  'mail.deleteMsgs.messageOne': '{n} Nachricht dauerhaft löschen? Sie kann nicht wiederhergestellt werden.',
  'mail.deleteMsgs.messageMany': '{n} Nachrichten dauerhaft löschen? Sie können nicht wiederhergestellt werden.',
  'mail.deleteMsgs.confirm': 'Dauerhaft löschen',

  // ── Suche (re #97) ───────────────────────────────────────────────────
  'search.history.label': 'Zuletzt:',
  'search.history.rerun': 'Suche erneut ausführen',
  'search.history.clear': 'Löschen',
  'search.history.clearTitle': 'Verlauf löschen',
  'search.history.clearAria': 'Suchverlauf löschen',
  'search.searching': 'Suche läuft…',
  'search.failed': 'Suche fehlgeschlagen.',
  'search.advanced.from.placeholder': 'Absendername oder Adresse',
  'search.advanced.to.placeholder': 'Empfängername oder Adresse',
  'search.advanced.subject.placeholder': 'Betreff enthält',
  'search.advanced.body.placeholder': 'Text enthält',

  // ── Postfach-Auswahl ─────────────────────────────────────────────────
  'mailbox.filter.placeholder': 'Postfächer filtern…',
  'mailbox.filter.aria': 'Postfächer filtern',

  // ── Fallback bei nicht gefundenem Postfach ───────────────────────────
  'mail.notFound.title': 'Nicht gefunden',
  'mail.notFound.lead': 'Unter dieser URL gibt es kein Postfach.',

  // ── JMAP setError-Typen (issue #17) ─────────────────────────────────
  // Wird angezeigt, wenn ein Email/set-Update als `notUpdated`
  // zurückkommt. Ohne diese Strings würde der Server-Fehlercode
  // (`notFound`, `forbidden`, …) wortwörtlich im Toast erscheinen.
  'mail.setError.notFound':           'Diese Nachricht gibt es nicht mehr.',
  'mail.setError.forbidden':          'Dafür fehlen dir die Rechte.',
  'mail.setError.invalidProperties':  'Die Änderung wurde als ungültig abgelehnt.',
  'mail.setError.overQuota':          'Dein Postfach hat das Speicher­limit erreicht.',
  'mail.setError.tooManyMailboxes':   'Zu viele Postfächer für diese Nachricht.',
  'mail.setError.mailboxHasChild':    'Dieser Ordner hat Unter­ordner; bitte erst löschen.',
  'mail.setError.serverFail':         'Der Server hat einen Fehler gemeldet.',
  'mail.setError.unknown':            'Da ging etwas schief.',

  // ── Selection chooser (issue #10) ────────────────────────────────────
  'select.all': 'Alle',
  'select.none': 'Keine',
  'select.read': 'Gelesen',
  'select.unread': 'Ungelesen',
  'select.starred': 'Markiert',
  'select.unstarred': 'Nicht markiert',
  'select.openMenu': 'Auswahl...',
  'select.deselectAll': 'Auswahl aufheben',
  'select.clearSelection': 'Auswahl löschen',
  'select.selectAll': 'Alle auswählen',
  'select.options': 'Auswahloptionen',
  // Whole-mailbox selection banner (issue #149). The page-side count is a
  // collapsed-thread row count (Konversationen); the mailbox-side count is
  // the raw stored-message total (Nachrichten) -- keep the two nouns
  // distinct so the numbers are never implicitly compared (re #255).
  'select.allPageSelected': 'Alle {count} Konversationen auf dieser Seite sind ausgewählt.',
  'select.selectAllInFolder': 'Alle {total} Konversationen im Postfach auswählen',
  'select.wholeMailboxActive': 'Alle {total} Konversationen im Postfach sind ausgewählt. Aktionen wirken auch auf zusätzliche Nachrichten in bereits angezeigten Konversationen.',
  'select.clearWholeMailbox': 'Nur diese Seite auswählen',
  // Whole-search-result-set selection banner (issue #207)
  'select.selectAllInSearch': 'Alle {total} passenden Nachrichten auswählen',
  'select.wholeSearchActive': 'Alle {total} passenden Nachrichten sind ausgewählt.',
  // Whole-mailbox bulk-job progress banner (issue #149)
  'bulkJob.preparing': 'Hintergrundaktion wird vorbereitet...',
  'bulkJob.progress': 'Hintergrundaktion läuft: {processed} von {total} Nachrichten verarbeitet.',
  'bulkJob.done': '{processed} Nachrichten erfolgreich verarbeitet.',
  'bulkJob.partial': '{processed} verarbeitet, {failed} fehlgeschlagen.',
  'bulkJob.failed': 'Hintergrundaktion fehlgeschlagen.',
  'bulkJob.dismiss': 'Schließen',

  // ── Bulk actions ────────────────────────────────────────────────────
  'bulk.selected': '{count} ausgewählt',
  'bulk.archive': 'Archivieren',
  'bulk.markRead': 'Als gelesen markieren',
  'bulk.markUnread': 'Als ungelesen markieren',
  'bulk.move': 'Verschieben...',
  'bulk.label': 'Labels...',
  'bulk.category': 'Kategorie...',
  'bulk.delete': 'Löschen',

  // Archive / delete toast summaries (re #515): shared by the
  // single-message and bulk-selection paths so both render through the
  // i18n table instead of a hardcoded English sentence.
  'mail.toast.archived': '{count} Nachricht archiviert',
  'mail.toast.archived.other': '{count} Nachrichten archiviert',
  'mail.toast.archivedPartial': '{ok} archiviert, {failed} fehlgeschlagen',
  'mail.toast.archiveNotInInbox': '{count} ausgewählte Nachricht ist nicht mehr im Posteingang; die Liste wurde aktualisiert',
  'mail.toast.archiveNotInInbox.other': '{count} ausgewählte Nachrichten sind nicht mehr im Posteingang; die Liste wurde aktualisiert',
  'mail.toast.deleted': '{count} Nachricht gelöscht',
  'mail.toast.deleted.other': '{count} Nachrichten gelöscht',
  'mail.toast.deletedPartial': '{ok} gelöscht, {failed} fehlgeschlagen',

  // ── Thread reader ───────────────────────────────────────────────────
  'thread.loading': 'Konversation wird geladen...',
  'thread.couldNotLoad': 'Konversation konnte nicht geladen werden.',
  'thread.retry': 'Erneut versuchen',
  'thread.empty': 'Diese Konversation enthält keine Nachrichten.',
  'thread.print': 'Drucken',
  'thread.subject.none': '(kein Betreff)',
  'thread.back': 'Zurück zur Liste',
  'thread.prevUnread': 'Vorherige ungelesene Konversation',
  'thread.nextUnread': 'Nächste ungelesene Konversation',
  // Thread-scope toolbar actions (re #60, re #98). Labels intentionally
  // do NOT repeat "Konversation" — the toolbar is the thread toolbar, the
  // prefix is redundant and noisy in the UI.
  'thread.archive': 'Archivieren',
  'thread.delete': 'Löschen',
  'thread.restore': 'Aus Papierkorb wiederherstellen',
  'thread.markUnread': 'Als ungelesen markieren',
  'thread.snooze': 'Zurückstellen',
  'thread.move': 'Verschieben',
  'thread.label': 'Labels',
  'thread.moreActions': 'Weitere Aktionen',
  'thread.markImportant': 'Als wichtig markieren',
  'thread.markNotImportant': 'Als nicht wichtig markieren',
  'thread.download': 'Konversation herunterladen',

  // ── Thread reader: selbst verfasste Karte ────────────────────────────
  'mail.thread.fromYou': 'Du',

  // ── Mailingliste-Chip (docs/design/web/requirements/16-mailing-lists.md) ──
  'mailingList.genericLabel': 'Mailingliste',
  'mailingList.chipTooltip': 'Mailingliste -- Listenaktionen öffnen',
  'mailingList.rawId': 'Listen-ID: {id}',
  'mailingList.action.viewArchive': 'Archiv ansehen',
  'mailingList.action.getHelp': 'Hilfe erhalten',
  'mailingList.action.replyToList': 'An Liste antworten',
  'mailingList.noActions': 'Keine Aktionen verfügbar',
  'mailingList.cleartextWarning':
    'Dieser Link ist unverschlüsselt; verwenden Sie den Link in der Nachricht, wenn Sie ihm vertrauen.',

  // ── Abbestellen (docs/design/web/requirements/14-unsubscribe.md) ──────
  'unsubscribe.button': 'Abbestellen',
  'unsubscribe.cleartextWarning':
    'Der Abbestell-Link des Absenders ist unverschlüsselt; verwenden Sie den Link in der Nachricht, wenn Sie ihm vertrauen.',
  'unsubscribe.toast.success': 'Von {sender} abbestellt',
  'unsubscribe.toast.failed': 'Abbestellen fehlgeschlagen',
  'unsubscribe.toast.openLink': 'Link öffnen',
  'unsubscribe.toast.sendEmail': 'E-Mail senden',

  // ── Auf-Abruf-Übersetzung (issue #84) ───────────────────────────────
  // Schaltfläche erscheint, wenn die erkannte Sprache des Nachrichtentexts
  // von der aktiven Benutzeroberflächen-Sprache abweicht.
  'msg.translate.button': 'Übersetzen',
  'msg.translate.showOriginal': 'Original anzeigen',
  'msg.translate.showTranslation': 'Übersetzung anzeigen',
  'msg.translate.translating': 'Wird übersetzt...',
  // Dauerhafte Sprachunterdrückung: {lang} ist der Anzeigename der erkannten Sprache.
  // Für Sprachen ohne Katalogeintrag wird der nackte ISO-639-1-Code verwendet.
  'msg.translate.neverTranslate': '{lang} nie übersetzen',
  'msg.translate.error.unavailable': 'Übersetzung ist auf diesem Server nicht aktiviert.',
  'msg.translate.error.tooLong': 'Nachricht ist zu lang zum Übersetzen.',
  'msg.translate.error.upstream': 'Fehler beim Übersetzungsdienst. Bitte erneut versuchen.',
  'msg.translate.error.network': 'Übersetzungsdienst nicht erreichbar.',
  'msg.translate.error.badRequest': 'Übersetzungsanfrage war ungültig.',
  // Einmaliger Einwilligungshinweis: erklärt, dass der Nachrichtentext über
  // das herold-Backend an den vom Betreiber konfigurierten externen
  // Übersetzungsdienst übermittelt wird.
  'msg.translate.consent.title': 'Nachricht übersetzen?',
  'msg.translate.consent.body':
    'Der Nachrichtentext wird an den vom Betreiber konfigurierten externen Übersetzungsdienst übermittelt. Keine weiteren Daten (Adressen, Kopfzeilen, Metadaten) werden gesendet.',
  'msg.translate.consent.accept': 'Übersetzen',
  'msg.translate.consent.cancel': 'Abbrechen',

  // ── Message-scope strings ────────────────────────────────────────────
  // Siehe re #98: die gesamte per-Nachricht-Aktionsfläche wurde entfernt.
  // Antworten / Weiterleiten leben in der festen Antwortleiste; Konversa-
  // tions-Verben (Stummschalten, Spam, Phishing, blockieren, Wiederher-
  // stellen, archivieren, ungelesen markieren, Snooze, verschieben, Label,
  // Drucken) leben in der Konversations-Symbolleiste; Reaktionen sind in
  // der Titelzeile der Nachricht.
  'msg.reply': 'Antworten',
  'msg.replyAll': 'Allen antworten',
  'msg.forward': 'Weiterleiten',
  'msg.react': 'Reagieren',
  'msg.muteThread': 'Konversation stummschalten',
  'msg.unmuteThread': 'Stummschaltung aufheben',
  'msg.reportSpam': 'Spam melden',
  'msg.reportPhishing': 'Phishing melden',
  'msg.notSpam': 'Kein Spam',
  'msg.blockSender': 'Absender blockieren',
  'msg.inspectClassification': 'Warum wurde dies so eingestuft?',
  'msg.imagesBlocked': 'Externe Bilder werden blockiert.',
  'msg.loadImages': 'Bilder laden',
  'msg.alwaysFrom': 'Immer von {sender}',
  // Failed-image retry (issue #162, REQ-EXTIMG-71/73).
  'msg.imagesFailed': '{count} Bilder konnten nicht geladen werden.',
  'msg.retryImages': 'Bilder erneut laden',
  'msg.retryingImages': 'Lade erneut...',
  'msg.imagesStillFailed': 'Bilder weiterhin nicht verfügbar.',
  // Permanent-failure reason categories (issue #271, REQ-EXTIMG-71/73
  // refinement) -- shown alongside/instead of the retry button when
  // Email.failedImageReason is non-null.
  'msg.imagesFailedReason.blockedByPolicy': 'Bilder durch Sicherheitsrichtlinie blockiert.',
  'msg.imagesFailedReason.notFound': 'Bilder nicht mehr verfügbar.',
  'msg.imagesFailedReason.unsupported': 'Bildformat nicht unterstützt.',
  'msg.imagesFailedReason.tooLarge': 'Bilder zu groß.',
  'msg.imagesFailedReason.other': 'Bilder konnten nicht geladen werden.',
  // Banner für zurückgestellte Nachrichten (issue #469): erscheint bei einer
  // Nachricht mit gesetztem snoozedUntil. Nennt das Zielpostfach nur, wenn es
  // vom Posteingang des Kontos abweicht.
  'msg.snooze.banner': 'Zurückgestellt bis {time}.',
  'msg.snooze.bannerToMailbox': 'Zurückgestellt bis {time}, kehrt zurück nach {mailbox}.',
  'msg.snooze.cancel': 'Abbrechen',
  // Rückkehr-Banner (issue #469): erscheint bei einer Nachricht mit
  // gesetztem snoozeWokeAt -- sie ist gerade in den Posteingang
  // zurückgekehrt, weil ihre Erinnerung fällig wurde. Wird vom Server
  // (und damit auch dieser Banner) gelöscht, sobald die Nachricht
  // gelesen oder erneut zurückgestellt wird.
  'msg.snoozeWoke.banner': 'Diese Nachricht ist zurückgekehrt, weil eine für {time} gestellte Erinnerung fällig wurde.',
  // Kompakte Markierung in der Listenzeile (issue #469) für eine
  // zurückgekehrte Nachricht, neben den übrigen Zeilen-Badges.
  'mail.row.woke': 'Erinnerung',
  'mail.row.woke.tooltip': 'Zurückgekehrt, weil eine für {time} gestellte Erinnerung fällig wurde.',
  // Abgeschnittene Nachricht wird vollständig geladen (Forgejo #48).
  'msg.body.loadingFull': 'Vollständige Nachricht wird geladen...',
  // Zugängliche Bezeichnung für den Ladespinner, während der iframe
  // rendert und die Höhe noch nicht gemessen wurde (Forgejo #47 follow-up).
  'msg.body.renderingAria': 'Nachricht wird geladen...',
  // Beschriftung der Trennlinie zwischen aneinandergehängten
  // htmlBody-/textBody-Teilen (re #258 follow-up) -- z. B. die Notiz eines
  // Weiterleiters vor der weitergeleiteten Original-Nachricht. Deutsch
  // verwendet den üblichen Mailclient-Begriff, auch wenn der Teil nicht
  // immer streng eine Weiterleitung ist (englisch: "Included message").
  'msg.body.includedMessage': 'Weitergeleitete Nachricht',
  'msg.noBody': '(kein Inhalt)',
  'msg.noSender': '(kein Absender)',
  'msg.recipientsTo': 'an {first}',
  'msg.recipientsToMany': 'an {first} und {others} weitere Person',
  'msg.recipientsToManyOther': 'an {first} und {others} weitere Personen',

  // ── Per-message kebab menu (REQ-UI-21b, REQ-MAIL-130..142) ──────────
  'msg.kebab.openLabel': 'Weitere Aktionen',
  'msg.kebab.markUnread': 'Als ungelesen markieren',
  'msg.kebab.markRead': 'Als gelesen markieren',
  'msg.kebab.markUnreadFromHere': 'Ab hier als ungelesen markieren',
  'msg.kebab.move': 'Verschieben nach...',
  'msg.kebab.delete': 'Diese Nachricht löschen',
  'msg.kebab.download': 'Nachricht herunterladen',
  'msg.kebab.showOriginal': 'Original anzeigen',
  'msg.kebab.print': 'Diese Nachricht drucken',
  'msg.rawSource.title': 'Original-Nachrichtenquelltext',
  'msg.rawSource.copy': 'Kopieren',
  'msg.rawSource.copied': 'Kopiert',
  'msg.rawSource.download': 'Herunterladen',
  'msg.rawSource.close': 'Schließen',
  'msg.rawSource.loading': 'Quelltext wird geladen…',
  'msg.rawSource.error': 'Quelltext konnte nicht geladen werden',
  'msg.rawSource.truncated':
    'Es werden die ersten 64 KB der Nachricht angezeigt. Über „Herunterladen“ kann das vollständige Original gespeichert werden.',

  // ── Compose ─────────────────────────────────────────────────────────
  // ── Empfänger-Warnungen (re #37) ────────────────────────────────────
  'compose.recipient.invalid': 'Keine gültige E-Mail-Adresse: {token}',
  // ── Empfänger zwischen Feldern verschieben, Drag-and-Drop + Tastatur (re #272) ──
  'compose.recipient.move': 'Verschieben',
  'compose.recipient.moveAria': '{name} in ein anderes Feld verschieben',
  'compose.recipient.moveTo': 'Nach {field} verschieben',

  'compose.title.new': 'Neue Nachricht',
  'compose.title.reply': 'Antwort',
  'compose.title.forward': 'Weiterleitung',
  'compose.minimize': 'Minimieren',
  'compose.fullScreen': 'Vollbild',
  'compose.exitFullScreen': 'Vollbild verlassen',
  'compose.close': 'Verfassen schließen',
  'compose.from': 'Von',
  'compose.to': 'An',
  'compose.cc': 'Cc',
  'compose.bcc': 'Bcc',
  'compose.subject': 'Betreff',
  'compose.body': 'Nachricht',
  'compose.toggleCcBcc': 'Cc / Bcc',
  'compose.send': 'Senden',
  'compose.sending': 'Senden...',
  'compose.discard': 'Verwerfen',
  'compose.attach': 'Anhängen',
  'compose.attached': 'Anhänge',
  'compose.dropToAttach': 'Hier ablegen zum Anhängen',
  'compose.dropInline': 'Bild hier ablegen zum Einbetten',
  'compose.dropAttach': 'Datei hier ablegen zum Anhängen',
  'compose.moveToAttachments': 'Als Anhang verschieben',
  'compose.discardConfirm.title': 'Diese Nachricht verwerfen?',
  'compose.discardConfirm.message': 'Der Entwurf geht verloren.',
  'compose.discardConfirm.confirm': 'Verwerfen',
  'compose.discardConfirm.cancel': 'Weiter bearbeiten',
  'compose.from.picker.aria': 'Absender-Identität',
  'compose.from.picker.open': 'Absender-Identität ändern',
  'compose.from.chip.verifying': 'Bestätigung ausstehend',
  'compose.from.chip.unverified': 'Nicht bestätigt',
  'compose.from.chip.external': 'Externer SMTP fehlt',
  'compose.from.chip.setupNeeded': 'Einrichtung erforderlich',
  'compose.from.chip.broken': 'Auth fehlgeschlagen',
  'compose.from.chip.unreachable': 'Nicht erreichbar',
  'compose.from.chip.notProbed': 'Nicht geprüft',
  'compose.from.disabled.unverified': 'Bestätigen Sie diese Adresse, bevor Sie damit senden können.',
  'compose.from.disabled.verifying': 'Warte auf Bestätigung dieser Adresse.',
  'compose.from.disabled.external': 'Richten Sie externe SMTP-Übermittlung ein, bevor Sie von dieser Adresse senden.',
  'compose.from.disabled.setupNeeded': 'Richten Sie externe SMTP-Übermittlung ein, bevor Sie von dieser Adresse senden.',
  'compose.from.disabled.broken': 'Externe SMTP-Authentifizierung für diese Adresse fehlgeschlagen.',
  'compose.from.disabled.unreachable': 'Der externe SMTP-Server dieser Adresse ist nicht erreichbar.',
  'compose.from.disabled.notProbed': 'Die externe SMTP-Verbindung dieser Adresse wurde noch nicht überprüft.',
  'compose.from.sendDisabled.unverified': 'Bestätigen Sie diese Identität, bevor Sie senden.',
  'compose.from.sendDisabled.verifying': 'Diese Identität wartet auf Bestätigung — Senden noch nicht möglich.',
  'compose.from.sendDisabled.external': 'Externe SMTP-Übermittlung ist für diese Identität nicht eingerichtet.',
  'compose.from.sendDisabled.authFailed': 'Der externe SMTP-Server hat die gespeicherten Zugangsdaten für diese Identität abgelehnt.',
  'compose.from.sendDisabled.unreachable': 'Der externe SMTP-Server dieser Identität ist nicht erreichbar.',
  'compose.from.sendDisabled.notProbed': 'Die externe SMTP-Verbindung dieser Identität wurde noch nicht überprüft.',
  'compose.from.sendDisabled.settings': 'Identitätseinstellungen öffnen',
  'compose.from.sendDisabled.test': 'Verbindung testen',
  'compose.from.sendDisabled.testing': 'Teste...',
  'compose.from.sendDisabled.testOk': 'Verbindungstest erfolgreich.',
  'compose.from.sendDisabled.testFailed': 'Verbindungstest fehlgeschlagen: {detail}',
  'compose.from.sendDisabled.noIdentity': 'Keine Identität zum Senden verfügbar.',
  // Inline-Verfassen-Aktionen (re #38, re #34).
  'compose.sendAndArchive': 'Senden + Archivieren',
  'compose.send.forbiddenFrom':
    'Nicht gesendet: Sie dürfen nicht als {address} senden. Wählen Sie einen anderen Absender, fügen Sie die Adresse als bestätigte Identität hinzu oder bitten Sie Ihren Administrator um einen Alias.',
  'compose.popOut': 'Ausklappen',

  // ── Formatierungsleiste im Editor (re #97) ──────────────────────────
  'composeToolbar.aria': 'Formatierung',
  'composeToolbar.bold': 'Fett',
  'composeToolbar.italic': 'Kursiv',
  'composeToolbar.underline': 'Unterstrichen',
  'composeToolbar.bulletList': 'Aufzählung',
  'composeToolbar.orderedList': 'Nummerierte Liste',
  'composeToolbar.blockquote': 'Zitatblock',
  'composeToolbar.linkAdd': 'Link einfügen',
  'composeToolbar.linkRemove': 'Link entfernen',
  'composeToolbar.linkPrompt.title': 'Link einfügen',
  'composeToolbar.linkPrompt.confirm': 'Einfügen',
  'composeToolbar.image': 'Bild einfügen',
  'composeToolbar.imageBadType': 'Bitte Bilddateien auswählen (PNG, JPEG, GIF, WebP).',
  'composeToolbar.imageUploadFailed': 'Hochladen fehlgeschlagen: {name}',

  // ── Attachment list ──────────────────────────────────────────────────
  'att.attachments': '{count} Anhang',
  'att.attachments.other': '{count} Anhänge',
  'att.downloadAll': 'Alle herunterladen ({count})',
  'att.attachmentsOnly': 'Nur Anhänge',
  'att.download': 'Herunterladen',
  'att.noUrl': 'Keine URL',
  'att.view': 'Anzeigen',
  'att.close': 'Schließen',
  'att.headerIcon.label': 'Hat Anhang',
  'att.aria.open': '{name} öffnen',
  'att.aria.download': '{name} herunterladen',
  'att.lightbox.position': '{current} von {total}',
  'att.lightbox.prev': 'Vorheriger Anhang',
  'att.lightbox.next': 'Nächster Anhang',
  'att.lightbox.loading': 'Anhang wird geladen...',
  'att.lightbox.error': 'Dieser Anhang konnte nicht geladen werden.',
  'mail.trimmed.hide': 'Zitat ausblenden',

  // ── Pickers (move / label / etc.) ────────────────────────────────────
  'picker.close': 'Schließen',
  'movePicker.title.single': 'Label wählen',
  'movePicker.title.bulk': '{count} Nachricht verschieben nach',
  'movePicker.title.bulk.other': '{count} Nachrichten verschieben nach',
  'movePicker.filter': 'Label filtern...',
  'movePicker.empty': 'Keine anderen Labels verfügbar.',
  'movePicker.empty.filter': 'Keine Labels passen zu "{filter}".',
  'labelPicker.title.single': 'Labels zuweisen',
  'labelPicker.title.bulk': '{count} Nachricht mit Labels versehen',
  'labelPicker.title.bulk.other': '{count} Nachrichten mit Labels versehen',
  'labelPicker.filter': 'Label filtern oder anlegen...',
  'labelPicker.empty':
    'Noch keine Labels. Tippe oben einen Namen ein, um ein Label anzulegen.',
  'labelPicker.empty.filter': 'Keine Labels passen zu "{filter}".',
  'labelPicker.create': 'Label "{name}" anlegen',
  'labelPicker.done': 'Fertig',

  // ── Categories settings ──────────────────────────────────────────────
  'cat.currentCategories': 'Aktuelle Kategorien',
  'cat.currentCategories.hint':
    'Dies sind die Kategorien, die das Sprachmodell aktuell verwendet, abgeleitet aus dem Prompt oben. Bearbeite den Prompt, um sie zu ändern.',
  'cat.currentCategories.empty':
    'Noch keine Kategorien. Kategorien erscheinen hier, sobald die nächste Nachricht klassifiziert wurde.',
  'cat.move.moved': 'Verschoben nach {category}',
  'cat.rule.offer': 'Mails von {sender} immer als {category} einordnen',
  'cat.rules.heading': 'Absenderregeln',
  'cat.rules.hint':
    'Mails dieser Absender werden immer in die angegebene Kategorie einsortiert, ohne den Klassifizierer zu befragen.',
  'cat.rules.empty': 'Noch keine Absenderregeln.',
  'cat.rules.sender': 'Absender',
  'cat.rules.category': 'Kategorie',
  'cat.rules.delete': 'Löschen',
  'cat.rules.deleteAria': 'Regel für {sender} löschen',
  'cat.prompt.heading': 'Klassifizierungs-Prompt',
  'cat.prompt.hint':
    'Der Prompt, den das Sprachmodell zur Klassifizierung deiner Nachrichten in Kategorien verwendet. Anpassungen wirken sich auf zukünftige (und neu klassifizierte) Nachrichten aus. Max. 32 KB.',
  'cat.prompt.reset': 'Auf Standard zurücksetzen',
  'cat.prompt.save': 'Prompt speichern',
  'cat.disclosure.heading': 'Wie deine Nachrichten klassifiziert werden',
  'cat.disclosure.hint':
    'Dies ist der Prompt, der zur Kategorisierung deiner E-Mails verwendet wird. Deine Nachrichten werden zusammen mit diesem Prompt an den konfigurierten Klassifizierungs-Endpunkt von herold gesendet.',
  'cat.recategorise.heading': 'Posteingang neu klassifizieren',
  'cat.recategorise.hint':
    'Führt die Klassifizierung für deinen letzten Posteingang erneut aus (bis zu 1000 Nachrichten). Die Ergebnisse werden im Hintergrund aktualisiert.',
  'cat.recategorise.run': 'Posteingang neu klassifizieren',
  'cat.recategorise.running': 'Läuft...',
  'cat.recategorise.notAvailable': 'Auf diesem Server nicht verfügbar.',
  'cat.recategorise.inProgress':
    'Neu-Klassifizierung läuft -- Ergebnisse werden automatisch aktualisiert.',
  'cat.recategorise.runTitle': 'Aktuellen Posteingang neu klassifizieren',
  'cat.recategorise.disabledTitle':
    'Massen-Neu-Klassifizierung ist auf diesem Server nicht aktiviert',
  'cat.disclosure.defaultNotLoaded': '(Standard-Prompt -- noch nicht geladen.)',
  'cat.prompt.resetTitle': 'Auf den ausgelieferten Standard-Prompt zurücksetzen',

  // ── Settings ────────────────────────────────────────────────────────
  'settings.title': 'Einstellungen',
  'settings.account': 'Konto',
  'settings.security': 'Sicherheit',
  'settings.appearance': 'Darstellung',
  'settings.mail': 'E-Mail',
  'settings.theme': 'Erscheinungsbild',
  'settings.theme.system': 'System',
  'settings.theme.light': 'Hell',
  'settings.theme.dark': 'Dunkel',
  'settings.language': 'Sprache',
  'settings.language.en': 'Englisch',
  'settings.language.de': 'Deutsch',
  'settings.displayName.label': 'Anzeigename',
  'settings.displayName.helper':
    "Wird im Von-Feld ausgehender E-Mails als 'Name' <Adresse> angezeigt.",
  'settings.save': 'Speichern',
  'settings.saved': 'Einstellungen gespeichert',
  'settings.saveFailed': 'Einstellungen konnten nicht gespeichert werden',
  'settings.avatar.title': 'Profilbild',
  'settings.avatar.change': 'Ändern…',
  'settings.avatar.remove': 'Entfernen',
  'settings.avatar.pickNew': 'Datei auswählen',
  'settings.avatar.applyToAll.title':
    'Dieses Profilbild für alle Identitäten verwenden?',
  'settings.avatar.applyToAll.message':
    'Sie haben {count} Identitäten. Dieses Bild auf alle anwenden?',
  'settings.avatar.applyToAll.confirm': 'Ja, auf alle anwenden',
  'settings.avatar.applyToAll.cancel': 'Nur diese Identität',
  'settings.avatar.xface.title': 'Profilbild in ausgehender Post einbetten?',
  'settings.avatar.xface.message':
    'Wenn aktiviert, wird Ihr Profilbild als X-Face / Face-Header an jede Nachricht angehängt, die Sie von dieser Identität senden. Empfänger mit E-Mail-Clients, die diese Header unterstützen, sehen Ihr Bild neben Ihrem Namen.',
  'settings.avatar.xface.confirm': 'Ja, aktivieren',
  'settings.avatar.xface.cancel': 'Nein, danke',
  'settings.avatar.upload.failed': 'Hochladen fehlgeschlagen: {reason}',
  'settings.avatar.upload.tooLarge':
    'Bild ist nach Komprimierung zu groß. Bitte ein kleineres wählen.',
  // Profilbild-Aufnahme / Zuschnitt-Dialog (re #97)
  'settings.avatar.capture.title': 'Profilbild auswählen',
  'settings.avatar.capture.dropPrompt': 'Bild hierher ziehen oder eine Quelle wählen:',
  'settings.avatar.capture.chooseFile': 'Datei wählen',
  'settings.avatar.capture.takePhoto': 'Foto aufnehmen',
  'settings.avatar.capture.cameraUnavailable': 'Kamera nicht verfügbar',
  'settings.avatar.capture.snapshotFailedNoCtx': 'Aufnahme fehlgeschlagen: kein 2D-Kontext',
  'settings.avatar.capture.snapshotFailedEmpty': 'Aufnahme fehlgeschlagen: leeres Canvas',
  'settings.avatar.capture.decodeFailed': 'Bild konnte nicht dekodiert werden',
  'settings.avatar.capture.decodeFailedReason': 'Bild konnte nicht dekodiert werden: {reason}',
  'settings.avatar.capture.emptyFile': 'Bild konnte nicht dekodiert werden: die Datei ist leer',
  'settings.avatar.capture.takePhotoTitle': 'Foto aufnehmen',
  'settings.avatar.capture.back': 'Zurück',
  'settings.avatar.capture.snapshot': 'Aufnehmen',
  'settings.avatar.capture.cropTitle': 'Bild zuschneiden',
  'settings.avatar.capture.reset': 'Zurücksetzen',
  'settings.avatar.capture.useThis': 'Übernehmen',
  'settings.avatar.capture.sourceAlt': 'Quelle',

  // Identitäts-Bearbeitungs-Dialog (re #97)
  'settings.identityEdit.title': 'Identität bearbeiten',
  'settings.identityEdit.discardConfirm':
    'Ungespeicherte Änderungen verwerfen?',
  'settings.identityEdit.saveAll': 'Speichern',
  'settings.identityEdit.cancel': 'Abbrechen',
  'settings.identityEdit.replyTo': 'Antwort-an-Adresse',
  'settings.identityEdit.replyToHelper':
    'Optional. Wenn gesetzt, gehen Antworten an diese Adresse statt an die Von-Adresse.',
  'settings.identityEdit.bcc': 'Bcc-Adresse (Auto-Bcc beim Senden)',
  'settings.identityEdit.bccHelper':
    'Optional. Jede aus dieser Identität gesendete Nachricht wird still an diese Adresse kopiert.',
  'settings.identityEdit.signaturePlain': 'Signatur (Klartext)',
  'settings.identityEdit.signatureHtml': 'Signatur (HTML)',
  'settings.identityEdit.signatureHtmlHelper':
    'Rohes HTML, das an ausgehende HTML-Nachrichten angehängt wird. Leer lassen, um auf die Klartext-Signatur zurückzugreifen.',
  'settings.identityEdit.invalidEmail':
    'Gültige E-Mail-Adresse eingeben oder leer lassen.',
  'settings.identityEdit.back': 'Zurück zu den Identitäten',
  'settings.identityEdit.notFound': 'Diese Identität wurde nicht gefunden.',
  'settings.identityEdit.saving': 'Wird gespeichert…',
  'settings.identityEdit.saved': 'Gespeichert',
  'settings.identityEdit.saveFailed': 'Speichern fehlgeschlagen',
  'settings.identityEdit.replyToHeading': 'Antwort-an und Bcc',

  // Identitäts-Aliasadressen (issue #387)
  'settings.identityEdit.aliasesHeading': 'Aliasadressen',
  'settings.identityEdit.aliasesHelper':
    'Adressen, die diese Identität auswählen, wenn auf eine an sie gesendete oder zugestellte Nachricht geantwortet wird. Sie erscheinen nie im Von-Header.',
  'settings.identityEdit.aliasesEmpty': 'Noch keine Aliasadressen.',
  'settings.identityEdit.aliasAddLabel': 'Aliasadresse',
  'settings.identityEdit.aliasPlaceholder': 'alias@example.com',
  'settings.identityEdit.aliasAdd': 'Hinzufügen',
  'settings.identityEdit.aliasRemoveAria': 'Alias {email} entfernen',
  'settings.identityEdit.aliasDuplicate': 'Diese Adresse ist bereits in der Liste.',
  'settings.identityEdit.aliasIsPrimary':
    'Dies ist bereits die primäre Adresse dieser Identität.',

  // Identitäten-Liste (REQ-SET-IDENT-01..08, re #20)
  'settings.identityList.heading': 'Identitäten',
  'settings.identityList.addBtn': 'Identität hinzufügen',
  'settings.identityList.addTooltip': 'Neue Absende-Identität hinzufügen',
  'settings.identityList.defaultRadioAria':
    '{email} als Standard festlegen',
  'settings.identityList.defaultRadioDisabledTitle':
    'Nur verifizierte Identitäten können Standard sein.',
  'settings.identityList.editRowAria': '{email} bearbeiten',
  'settings.identityList.editBtn': 'Bearbeiten',
  'settings.identityList.defaultBadge': 'Standard',
  'settings.identityList.chip.verified': 'Verifiziert',
  'settings.identityList.chip.verifying': 'Verifikation ausstehend',
  'settings.identityList.chip.unverified': 'Nicht verifiziert',
  'settings.identityList.chip.setupNeeded': 'Einrichtung erforderlich',
  'settings.identityList.chip.broken': 'SMTP-Fehler',
  'settings.identityList.radioDisabled.setupNeeded':
    'Externen SMTP einrichten, bevor diese Identität als Standard gesetzt werden kann.',
  'settings.identityList.radioDisabled.broken':
    'SMTP-Konfiguration korrigieren, bevor diese Identität als Standard gesetzt werden kann.',
  'settings.identityList.verifyBtn': 'Verifizieren',
  'settings.identityList.verifyTooltip': 'Bestätigungscode eingeben',
  'settings.identityList.resendBtn': 'Erneut senden',
  'settings.identityList.resendTooltip': 'Bestätigungs-E-Mail erneut senden',
  'settings.identityList.externalDisabledTitle':
    'Externer SMTP-Versand ist für diese Identität nicht konfiguriert.',
  'settings.identityList.defaultChanged': 'Standard-Identität aktualisiert',
  'settings.identityList.defaultChangeFailed':
    'Standard-Identität konnte nicht geändert werden',
  'settings.identityList.rowMenuAria': 'Aktionen für {email}',
  'settings.identityList.deleteBtn': 'Löschen',
  'settings.identityList.deleteConfirmTitle': 'Diese Identität löschen?',
  'settings.identityList.deleteConfirmMessage':
    'Die Identität {email} löschen? Sie können dann nicht mehr von dieser Adresse senden. Dies kann nicht rückgängig gemacht werden.',
  'settings.identityList.deleteConfirm': 'Identität löschen',
  'settings.identityList.deleted': 'Identität {email} gelöscht',
  'settings.identityList.deleteFailed': 'Identität konnte nicht gelöscht werden',

  // Identitäten-Assistent (REQ-SET-IDENT-30..33, re #21)
  'settings.identityWizard.title': 'Identität hinzufügen',
  'settings.identityWizard.close': 'Schließen',
  'settings.identityWizard.cancel': 'Abbrechen',
  'settings.identityWizard.next': 'Weiter',
  'settings.identityWizard.back': 'Zurück',
  'settings.identityWizard.done': 'Fertig',
  'settings.identityWizard.skip': 'Überspringen',
  'settings.identityWizard.create': 'Erstellen',
  'settings.identityWizard.creating': 'Erstelle…',
  'settings.identityWizard.step1Title': 'Adresse',
  'settings.identityWizard.step1Intro':
    'Geben Sie die E-Mail-Adresse an, für die diese Identität gelten soll. Wir senden eine Bestätigungsnachricht; Sie geben den 6-stelligen Code ein oder folgen dem Link in der Nachricht.',
  'settings.identityWizard.emailLabel': 'E-Mail-Adresse',
  'settings.identityWizard.emailHelper':
    'Die Adresse, von der aus Sie senden möchten.',
  'settings.identityWizard.emailInvalid': 'Gültige E-Mail-Adresse eingeben.',
  'settings.identityWizard.displayNameLabel': 'Anzeigename (optional)',
  'settings.identityWizard.displayNameHelper':
    'Wird Empfängern neben der E-Mail-Adresse angezeigt.',
  'settings.identityWizard.domainBlocked':
    'Dieser Server erlaubt keine Identitäten für {domain} — bitte wenden Sie sich an Ihre Administrator:in.',
  'settings.identityWizard.emailExists':
    'Für diese E-Mail-Adresse existiert bereits eine Identität.',
  'settings.identityWizard.createFailed':
    'Identität konnte nicht erstellt werden. Bitte erneut versuchen.',
  'settings.identityWizard.step2Title': 'Adresse bestätigen',
  'settings.identityWizard.step2Intro':
    'Wir haben eine Bestätigungs-E-Mail an {email} gesendet. Klicken Sie auf den Link in der Nachricht oder geben Sie den 6-stelligen Code unten ein.',
  'settings.identityWizard.codeLabel': 'Bestätigungscode',
  'settings.identityWizard.codeHelper':
    '6 Ziffern — führende Nullen einschließen. Codes laufen nach 24 Stunden ab.',
  'settings.identityWizard.codeInvalid': 'Genau 6 Ziffern eingeben.',
  'settings.identityWizard.codeWrong': 'Code stimmt nicht. Bitte E-Mail prüfen und erneut versuchen.',
  'settings.identityWizard.verify': 'Verifizieren',
  'settings.identityWizard.verifying': 'Verifiziere…',
  'settings.identityWizard.resend': 'E-Mail erneut senden',
  'settings.identityWizard.resending': 'Sende erneut…',
  'settings.identityWizard.resendOk': 'Bestätigungs-E-Mail erneut gesendet.',
  'settings.identityWizard.resendRateLimited': 'In {seconds} s erneut versuchen.',
  'settings.identityWizard.resendRateLimitedShort':
    'Bitte vor erneutem Senden warten.',
  'settings.identityWizard.cancelPendingNotice':
    'Beim Schließen bleibt die Identität in der „Verifikation ausstehend"-Liste — Sie können die Verifikation später in den Einstellungen abschließen.',
  'settings.identityWizard.discardPending': 'Verwerfen',
  'settings.identityWizard.keepPending': 'Ausstehend lassen',
  'settings.identityWizard.step3Title': 'Externes SMTP konfigurieren',
  'settings.identityWizard.step3Intro':
    'Diese Identität nutzt eine externe Domain. Konfigurieren Sie SMTP-Zugangsdaten, damit ausgehende E-Mails über {domain} gesendet werden.',
  'settings.identityWizard.step3SkipNote':
    'Sie können den SMTP-Versand später im Identitäten-Editor konfigurieren.',
  'settings.identityWizard.smtpHost': 'SMTP-Host',
  'settings.identityWizard.smtpPort': 'Port',
  'settings.identityWizard.smtpUser': 'Benutzername',
  'settings.identityWizard.smtpPassword': 'Passwort',
  'settings.identityWizard.smtpSecurity': 'Sicherheit',
  'settings.identityWizard.smtpSecurityStartTLS': 'STARTTLS',
  'settings.identityWizard.smtpSecurityImplicit': 'Implizites TLS',
  'settings.identityWizard.smtpSecurityNone': 'Keine (Klartext)',
  'settings.identityWizard.smtpHostRequired': 'Host wird benötigt.',
  'settings.identityWizard.smtpUserRequired': 'Benutzername wird benötigt.',
  'settings.identityWizard.smtpPasswordRequired': 'Passwort wird benötigt.',
  'settings.identityWizard.smtpPortInvalid':
    'Port muss zwischen 1 und 65535 liegen.',
  'settings.identityWizard.smtpSaveError':
    'SMTP-Einstellungen konnten nicht gespeichert werden: {message}',
  'settings.identityWizard.successToast': '{email} verifiziert',
  'settings.identityWizard.createdToast':
    'Bestätigungs-E-Mail an {email} gesendet',

  // Verifizierungs-Dialog (REQ-SET-IDENT-20..21, re #21)
  'settings.identityVerify.title': 'Identität verifizieren',
  'settings.identityVerify.close': 'Schließen',
  'settings.identityVerify.intro':
    'Wir haben eine Bestätigungsnachricht an {email} gesendet. Klicken Sie auf den Link in der Nachricht oder geben Sie den 6-stelligen Code unten ein.',
  'settings.identityVerify.codeLabel': 'Bestätigungscode',
  'settings.identityVerify.verify': 'Verifizieren',
  'settings.identityVerify.verifying': 'Verifiziere…',
  'settings.identityVerify.resend': 'E-Mail erneut senden',
  'settings.identityVerify.resending': 'Sende erneut…',
  'settings.identityVerify.resendOk': 'Bestätigungs-E-Mail erneut gesendet.',
  'settings.identityVerify.resendRateLimited': 'In {seconds} s erneut versuchen.',
  'settings.identityVerify.resendRateLimitedShort':
    'Bitte vor erneutem Senden warten.',
  'settings.identityVerify.successToast': '{email} verifiziert',
  'settings.identityVerify.cancel': 'Abbrechen',

  // Filter-Formular (re #97)
  'settings.filters.loading': 'Filter werden geladen…',
  'settings.filters.heading2': 'Filter',
  'settings.filters.create': 'Filter erstellen',
  'settings.filters.edit': 'Filter bearbeiten',
  'settings.filters.save': 'Filter speichern',
  'settings.filters.created': 'Filter erstellt',
  'settings.filters.updated': 'Filter aktualisiert',
  'settings.filters.intro':
    'Filter werden auf eingehende E-Mails in ihrer Reihenfolge angewendet (kleinste Ordnungsnummer zuerst). Mehrere Bedingungen werden mit UND verknüpft. Der rohe Sieve-Editor in den "Mail"-Einstellungen funktioniert parallel zu diesen strukturierten Filtern; beide Quellen koexistieren ohne Konflikt.',
  'settings.filters.empty': 'Noch keine Filter.',
  'settings.filters.unnamed': '(unbenannt)',
  'settings.filters.summaryIf': 'Wenn {conditions} → {actions}',
  'settings.filters.moveUp': 'Filter nach oben',
  'settings.filters.moveDown': 'Filter nach unten',
  'settings.filters.enabled': 'Aktiviert',
  'settings.filters.disabled': 'Deaktiviert',
  'settings.filters.editBtn': 'Bearbeiten',
  'settings.filters.deleteBtn': 'Löschen',
  'settings.filters.deleteAria': 'Filter löschen',
  'settings.filters.confirmDelete': 'Diesen Filter löschen?',
  'settings.filters.nameLabel': 'Name',
  'settings.filters.nameOptional': '(optional)',
  'settings.filters.namePlaceholder': 'Mein Filter',
  'settings.filters.enabledCheckbox': 'Aktiviert',
  'settings.filters.conditionsHeading': 'Bedingungen (UND verknüpft)',
  'settings.filters.addCondition': 'Bedingung hinzufügen',
  'settings.filters.noConditions': 'Keine Bedingungen — passt auf alle E-Mails.',
  'settings.filters.actionsHeading': 'Aktionen',
  'settings.filters.addAction': 'Aktion hinzufügen',
  'settings.filters.noActions': 'Keine Aktionen — der Filter trifft zu, tut aber nichts.',
  'settings.filters.removeCondition': 'Bedingung entfernen',
  'settings.filters.removeAction': 'Aktion entfernen',
  'settings.filters.conditionField': 'Bedingungs-Feld',
  'settings.filters.conditionOperator': 'Bedingungs-Operator',
  'settings.filters.conditionValue': 'Bedingungs-Wert',
  'settings.filters.actionKind': 'Aktions-Typ',
  'settings.filters.labelName': 'Label-Name',
  'settings.filters.forwardAddress': 'Weiterleitungs-Adresse',
  'settings.filters.forwardPlaceholder': 'weiterleiten@example.com',
  'settings.filters.fromPlaceholder': 'user@example.com oder *@example.com',
  'settings.filters.boolHasAttachment': '(Boolesch — passt auf Nachrichten mit Anhängen)',
  'settings.filters.test': 'Mit vorhandener Post testen',
  'settings.filters.testing': 'Wird getestet…',
  'settings.filters.testResult': 'Trifft auf {count} Konversationen in Ihrem Postfach zu.',
  'settings.filters.testResultOne': 'Trifft auf {count} Konversation in Ihrem Postfach zu.',
  'settings.filters.errMinCondition': 'Mindestens eine Bedingung ist erforderlich.',
  'settings.filters.errMinAction': 'Mindestens eine Aktion ist erforderlich.',
  'settings.filters.errDeleteApplyLabel':
    '"In Papierkorb verschieben" und "Label zuweisen" können nicht kombiniert werden: Die Lösch-Aktion bricht ab und das Label wird nie zugewiesen.',
  'settings.filters.errEmptyValue': 'Alle Bedingungs-Werte müssen ausgefüllt sein.',
  'settings.filters.errForwardRequired': 'Eine Weiterleitungs-Adresse ist erforderlich.',
  'settings.filters.errLabelRequired': 'Label-Name ist für die Aktion "Label zuweisen" erforderlich.',
  'settings.filters.summaryHasAttachment': 'hat Anhang',
  'settings.filters.summaryNoConditions': '(keine Bedingungen)',
  'settings.filters.summaryNoActions': '(keine Aktionen)',
  'settings.filters.summaryApplyLabel': 'Label zuweisen: {label}',
  'settings.filters.summaryForward': 'Weiterleiten an: {to}',
  'settings.filters.blockedHeading': 'Blockierte Absender',
  'settings.filters.blockedHint':
    'Nachrichten von blockierten Absendern werden bei Eintreffen in den Papierkorb verschoben. Verwenden Sie die Option "Absender blockieren" im Menü einer Nachricht, um einen Absender zu blockieren.',
  'settings.filters.blockedEmpty': 'Keine Absender blockiert.',
  'settings.filters.unblock': 'Entsperren',
  'settings.filters.field.from': 'Von',
  'settings.filters.field.to': 'An',
  'settings.filters.field.subject': 'Betreff',
  'settings.filters.field.fromDomain': 'Absender-Domain',
  'settings.filters.field.hasAttachment': 'Hat Anhang',
  'settings.filters.field.threadId': 'Konversations-ID',
  'settings.filters.op.contains': 'enthält',
  'settings.filters.op.equals': 'gleich',
  'settings.filters.op.wildcard': 'Platzhalter-Übereinstimmung',
  'settings.filters.action.skipInbox': 'Posteingang überspringen (bei Eingang archivieren)',
  'settings.filters.action.markRead': 'Als gelesen markieren',
  'settings.filters.action.applyLabel': 'Label zuweisen',
  'settings.filters.action.delete': 'In Papierkorb verschieben',
  'settings.filters.action.forward': 'An Adresse weiterleiten',
  'settings.filters.action.neverSpam': 'Nie als Spam einstufen (nicht in Junk zustellen)',

  // Sieve-Formular (re #97)
  'settings.sieve.noAccount': 'Kein Mail-Konto in dieser Sitzung',
  'settings.sieve.loadFailed': 'Sieve-Skript konnte nicht geladen werden',
  'settings.sieve.saveFailedReason': 'Speichern fehlgeschlagen: {reason}',
  'settings.sieve.saveFailed': 'Speichern fehlgeschlagen',
  'settings.sieve.saved': 'Sieve-Skript gespeichert',
  'settings.sieve.intro':
    'Sieve-Skripte werden serverseitig auf eingehende E-Mails angewendet. Phase 1 liefert ein einziges aktives Skript pro Konto; der Editor unten zeigt den rohen RFC-5228-/9007-Quelltext. Siehe {rfcLink} für die Sprache.',
  'settings.sieve.rfcLinkLabel': 'RFC 5228',
  'settings.sieve.name': 'Name',
  'settings.sieve.namePlaceholder': 'default',
  'settings.sieve.script': 'Skript',
  'settings.sieve.validationHeading': 'Sieve-Validierungsfehler:',

  // ── Diagnoseeinstellungen (REQ-CLOG-06) ──────────────────────────────
  'settings.diagnostics.heading': 'Diagnose',
  'settings.diagnostics.telemetry.label':
    'Anonyme Diagnoseprotokolle an meinen Mail-Server-Betreiber senden',
  // Geräteeigenes Debug-Protokoll (re #83): immer sichtbar, keine Anmeldung/TOTP nötig.
  'settings.diagnostics.devLog.heading': 'Client-Debugprotokoll (dieses Gerät)',
  'settings.diagnostics.devLog.toggle.label': 'Ausführliches Seiten-Debugging',
  'settings.diagnostics.devLog.toggle.hint':
    'Zeichnet Seitenereignisse im geräteeigenen Ringspeicher auf. Service-Worker-Ereignisse ' +
    '(Push, Benachrichtigungsklick) werden unabhängig von dieser Einstellung immer aufgezeichnet.',
  'settings.diagnostics.devLog.refreshBtn': 'Aktualisieren',
  'settings.diagnostics.devLog.copyBtn': 'Kopieren',
  'settings.diagnostics.devLog.copiedBtn': 'Kopiert',
  'settings.diagnostics.devLog.clearBtn': 'Leeren',
  'settings.diagnostics.devLog.empty': 'Noch keine Einträge.',
  // Eigenes serverseitiges Protokoll (re #83): verfügbar für jeden angemeldeten Nutzer.
  'settings.diagnostics.logCopy.heading': 'Mein Serverprotokoll',
  'settings.diagnostics.logCopy.hint':
    'Liest die eigenen Einträge aus dem serverseitigen Protokollpuffer.',
  'settings.diagnostics.logCopy.fetchBtn': 'Protokoll laden',
  'settings.diagnostics.logCopy.loading': 'Laden...',
  'settings.diagnostics.logCopy.copyBtn': 'Kopieren',
  'settings.diagnostics.logCopy.copiedBtn': 'Kopiert',
  'settings.diagnostics.logCopy.empty': 'Keine Protokolleinträge gefunden.',
  'settings.diagnostics.logCopy.error': 'Protokoll konnte nicht geladen werden.',

  // ── Datenschutzeinstellungen ──────────────────────────────────────────
  'settings.privacy.avatarLookup.label':
    'Absenderbilder aus E-Mail-Metadaten abrufen (Gravatar / X-Face / Face)',
  'settings.privacy.avatarLookup.hint':
    'Wenn aktiviert, kontaktiert die Suite Gravatar mit einem Einweg-Hash der E-Mail-Adresse jedes Absenders, um deren Bild abzurufen. Deaktivieren, um alle Absendersuchen lokal zu halten.',
  'settings.privacy.avatarLookup.confirmTitle':
    'Absenderbilder aus dem öffentlichen Web abrufen?',
  'settings.privacy.avatarLookup.confirmBody':
    'Wenn aktiviert, kontaktiert die Suite Gravatar mit einem Einweg-Hash der E-Mail-Adresse jedes Absenders. Der Absender sieht diese Abfrage nicht, aber Gravatars Protokolle schon. Die E-Mail-Adresse des Absenders verlässt Ihr Gerät nie im Klartext. Sie können dies jederzeit deaktivieren.',
  'settings.privacy.avatarLookup.confirmEnable': 'Suche aktivieren',
  'settings.privacy.avatarLookup.confirmCancel': 'Nur lokal bleiben',

  // ── Kontakt-Hovercard (REQ-MAIL-46) ─────────────────────────────────
  'contact.card.add': 'Kontakt hinzufügen',
  'contact.card.edit': 'Kontakt bearbeiten',
  'contact.card.copy': 'E-Mail-Adresse kopieren',
  'contact.card.copied': 'Kopiert',
  'contact.card.sendEmail': 'E-Mail senden',
  'contact.card.chat': 'Chat',
  'contact.card.video': 'Videoanruf starten',
  'contact.card.calendar': 'Termin planen',
  'contact.card.viewDetail': 'Detaillierte Ansicht anzeigen',
  'contact.view.edit': 'Bearbeiten',
  'contact.view.save': 'Speichern',
  'contact.view.cancel': 'Abbrechen',
  'contact.view.name': 'Name',
  'contact.view.email': 'E-Mail',
  'contact.view.saveSuccess': 'Kontakt gespeichert',
  'contact.view.saveError': 'Kontakt konnte nicht gespeichert werden',
  'contact.phone.mobile': 'Mobil',
  'contact.phone.work': 'Arbeit',
  'contact.phone.home': 'Privat',
  'contact.phone.fax': 'Fax',
  'contact.phone.other': 'Sonstige',

  // ── App switcher ────────────────────────────────────────────────────
  'app.mail': 'Mail',
  'app.calendar': 'Kalender',
  'app.contacts': 'Kontakte',
  'app.chat': 'Chat',
  'app.admin': 'Server-Verwaltung',
  'app.switch': 'Suite-Komponente wechseln',
  'shell.profile.menu': 'Konto-Menü',
  // ── Konto-Umschalter für getrennte Identitäten (Issue #212) ──────────
  'shell.profile.scopesLabel': 'Konten',
  'shell.profile.allMail': 'Alle E-Mails',
  'shell.profile.scopeUnreadAria': '{count} ungelesen',

  // ── Zeit ────────────────────────────────────────────────────────────
  'time.justNow': 'gerade eben',

  // ── Handbuch (re #58) ────────────────────────────────────────────────
  'sidebar.help': 'Hilfe',
  'manual.loading': 'Hilfe wird geladen...',
  'manual.loadError': 'Handbuch konnte nicht geladen werden.',
  'manual.empty': 'Kein Hilfeinhalt verfügbar.',
  'manual.toc.label': 'Inhaltsverzeichnis',
  'manual.onthispage.label': 'Auf dieser Seite',
  'manual.search.placeholder': 'Themen suchen...',
  'manual.search.label': 'Handbuch durchsuchen',
  'manual.search.noResults': 'Keine passenden Themen.',
  'manual.callout.info': 'Hinweis',
  'manual.callout.warning': 'Warnung',
  'manual.callout.caution': 'Vorsicht',
  'manual.req.label': 'Anforderung',
  'manual.code.copy': 'Kopieren',
  'manual.code.copied': 'Kopiert',

  // ── Drei-Punkte-Menü ────────────────────────────────────────────────
  // Wird vom ActionOverflowMenu in der Konversations-Symbolleiste
  // (re #60) und im Nachrichtenkopf (re #98) verwendet.
  'actions.moreActions': 'Weitere Aktionen',

  // ── Common ──────────────────────────────────────────────────────────
  'common.cancel': 'Abbrechen',
  'common.confirm': 'Bestätigen',
  'common.save': 'Speichern',
  'common.saving': 'Wird gespeichert...',
  'common.loading': 'Wird geladen...',
  'common.retry': 'Erneut versuchen',
  'common.revert': 'Zurücksetzen',
  'common.remove': 'Entfernen',
  'common.create': 'Erstellen',
  'common.copy': 'Kopieren',
  'common.copied': 'Kopiert',
  'common.close': 'Schließen',
  'common.back': 'Zurück',

  // ── Einstellungen: Bereichsüberschriften (re #97) ────────────────────
  'calendar.previous': 'Zurück',
  'calendar.today': 'Heute',
  'calendar.next': 'Weiter',
  'calendar.calendars': 'Kalender',
  'calendar.google': 'Google Kalender',
  'calendar.loading': 'Termine werden geladen...',
  'calendar.empty': 'Keine Termine in diesem Zeitraum.',
  'calendar.untitled': '(ohne Titel)',
  'calendar.allDay': 'Ganztägig',
  'calendar.detail': 'Termindetails',
  'calendar.recurring': 'Wiederkehrender Termin',
  'calendar.readOnly': 'Schreibgeschützt: importiert aus {provider} ({account}). Änderungen dort vornehmen.',
  'calendar.close': 'Schließen',
  'settings.calendar.google': 'Google Kalender',
  'settings.calendar.loading': 'Wird geladen...',
  'settings.calendar.hint': 'Die Kalender Ihres Google-Kontos in Herold anzeigen. Die importierten Kalender sind schreibgeschützt.',
  'settings.calendar.connect': 'Google Kalender verbinden',
  'settings.calendar.reconnect': 'Neu verbinden',
  'settings.calendar.connectedAs': 'Verbunden als {account}',
  'settings.calendar.needsConsent': 'Google benötigt erneut Ihre Zustimmung, bevor die Kalender aktualisiert werden können.',
  'settings.calendar.none': 'Noch keine Kalender importiert.',
  'settings.calendar.off': 'Ausgeschaltet',
  'settings.calendar.lastSync': 'Letzte Synchronisierung: {when}',
  'settings.calendar.notSynced': 'Noch nicht synchronisiert',
  'settings.calendar.show': '{name} importieren',
  'settings.calendar.disconnect': 'Trennen',
  'settings.calendar.disconnectTitle': 'Google Kalender trennen?',
  'settings.calendar.disconnectMessage': 'Die importierten Kalender und ihre Termine werden aus Herold entfernt. Ihr Google Kalender bleibt unverändert.',
  'settings.calendar.outcome.connected': 'Google Kalender ist verbunden.',
  'settings.calendar.outcome.cancelled': 'Das Verbinden mit Google Kalender wurde abgebrochen.',
  'settings.calendar.outcome.failed': 'Google Kalender konnte nicht verbunden werden. Versuchen Sie es erneut.',
  'settings.about': 'Über',
  'settings.notifications': 'Benachrichtigungen',
  'settings.apiKeys': 'API-Schlüssel',
  'settings.credentials': 'Aktive Anmeldedaten',
  'settings.privacy.heading': 'Datenschutz',
  'settings.categories.heading': 'Kategorien',
  'settings.filters.heading': 'Filter',
  'settings.sharedFiles.heading': 'Geteilte Dateien',
  'settings.accounts.heading': 'Konten',

  // ── Einstellungen: Konto-Bereich (re #97) ────────────────────────────
  'settings.account.signedInAs': 'Angemeldet als',
  'settings.account.signOut': 'Abmelden',
  'settings.account.identitiesHeading': 'Identitäten & Signaturen',
  'settings.account.noIdentities': 'Noch keine Identitäten geladen.',
  'settings.account.authFailedTitle':
    'Authentifizierung fehlgeschlagen — klicken zum erneuten Anmelden',
  'settings.account.unreachableTitle':
    'Externer Server nicht erreichbar — klicken zum Überprüfen der Konfiguration',
  'settings.account.authFailedBadge': 'Anmeldung fehlgeschlagen',
  'settings.account.unreachableBadge': 'Nicht erreichbar',
  'settings.account.externalBadge': 'Extern',
  'settings.account.externalBadgeTitle':
    'Externer SMTP-Versand konfiguriert — klicken zum Bearbeiten',
  'settings.account.configureExternal': 'Externen SMTP einrichten',
  'settings.account.configureExternalTitle': 'Externen SMTP-Versand einrichten',

  // ── Einstellungen: Darstellung (re #97) ──────────────────────────────
  'settings.appearance.themeHint':
    'System folgt der Systemeinstellung und passt sich live an, wenn Sie sie umschalten.',

  // ── Einstellungen: Mail-Bereich (re #97) ─────────────────────────────
  'settings.mail.undoSendWindow': 'Senden-rückgängig-Zeitfenster',
  'settings.mail.undoSendOff': 'Aus (sofortiger Versand)',
  'settings.mail.undoSendValue': '{seconds} s',
  'settings.mail.undoSendAria': 'Sekunden vor dem Versand',
  'settings.mail.undoSendHint':
    'Wenn aktiv, werden Nachrichten serverseitig zurückgehalten; der Toast-Knopf "Rückgängig" bricht den Versand ab.',
  'settings.mail.swipeLeft': 'Aktion bei Wischen nach links',
  'settings.mail.swipeRight': 'Aktion bei Wischen nach rechts',
  'settings.mail.swipeTouch': '(Touch)',
  'settings.mail.swipe.archive': 'Archivieren',
  'settings.mail.swipe.snooze': 'Zurückstellen',
  'settings.mail.swipe.delete': 'Löschen',
  'settings.mail.swipe.markRead': 'Als gelesen markieren',
  'settings.mail.swipe.label': 'Label…',
  'settings.mail.swipe.none': 'Keine',
  'settings.mail.vacationHeading': 'Abwesenheits-Auto-Antwort',
  'settings.mail.sieveHeading': 'Sieve-Filter',
  'settings.mail.spamHeading': 'Spam-Klassifizierer',
  'settings.mail.spamHint':
    'Der Prompt, der zur Klassifizierung Ihrer eingehenden Nachrichten als Spam verwendet wird. Ihre Nachrichten werden zusammen mit diesem Prompt an den konfigurierten Klassifizierungs-Endpunkt von Herold gesendet.',
  'settings.mail.spamLoading': 'Wird geladen…',
  'settings.mail.spamLoadError': 'Konnte nicht geladen werden',
  'settings.mail.spamModelLabel': 'Modell',
  'settings.mail.spamNoPrompt': 'Kein Spam-Prompt konfiguriert.',
  'settings.mail.coachHeading': 'Tastaturkürzel-Hilfe',
  'settings.mail.coachLabel': 'Hinweise einblenden',
  'settings.mail.composerEnterMode': 'Enter-Taste im Verfassen',
  'settings.mail.composerEnterMode.paragraph': 'Absatz',
  'settings.mail.composerEnterMode.linebreak': 'Zeilenumbruch',
  'settings.mail.composerEnterMode.hint':
    'Im Absatz-Modus erstellt Enter einen neuen Absatz und Shift+Enter einen Zeilenumbruch. Im Zeilenumbruch-Modus sind die Tasten vertauscht.',

  // ── Einstellungen: Benachrichtigungen (re #97) ───────────────────────
  'settings.notifications.soundsLabel': 'Benachrichtigungstöne',
  'settings.notifications.soundsHint':
    'Einen Ton abspielen, wenn eine neue Nachricht oder ein Anruf eingeht und dieser Tab geöffnet ist.',
  'settings.notifications.soundsAria': 'Benachrichtigungstöne',
  // Desktop-Benachrichtigungs-Toggle (re #23).
  'settings.notifications.externalAccountLabel': 'Anmeldung an externem Konto abgelehnt',
  'settings.notifications.externalAccountHint':
    'Dieses Gerät benachrichtigen, wenn ein externer Kalender, Mailserver oder Nachrichtenimport die Anmeldung ablehnt.',
  'settings.notifications.desktopLabel': 'Desktop-Benachrichtigungen',
  'settings.notifications.desktopHint':
    'Zeigt eine Desktop-Benachrichtigung für neue Posteingangs-Nachrichten an, wenn dieser Tab geöffnet ist und die Berechtigung erteilt wurde.',
  'settings.notifications.desktopAria': 'Desktop-Benachrichtigungen',
  // Konto-Benachrichtigungskanal (Issue #212, REQ-MAIL-SUB-06)
  'notifications.subAccountNewMail': 'Neue E-Mail in {name}',
  // Ladefehler der kontobezogenen Ansicht (Issue #212, REQ-MAIL-SUB-08)
  'subAccount.error.loadFailed': 'Dieses Konto konnte nicht geladen werden. Erneut versuchen.',
  'settings.accounts.notifications': 'Benachrichtigungen',
  'settings.accounts.notificationsHint': 'Desktop-Benachrichtigungen für neue E-Mails in diesem Konto',
  'settings.notifications.pushLabel': 'Push-Benachrichtigungen',
  'settings.notifications.pushDeniedHint':
    'Benachrichtigungen sind aus. Sie können sie in den Browser-Einstellungen wieder aktivieren.',
  'settings.notifications.pushForget': 'Entscheidung verwerfen',
  'settings.notifications.pushOnHint': 'Benachrichtigungen sind an.',
  'settings.notifications.pushUpdating': 'Wird aktualisiert…',
  'settings.notifications.pushDisable': 'Benachrichtigungen deaktivieren',
  'settings.notifications.pushOffHint':
    'Erhalten Sie Benachrichtigungen über neue Nachrichten und Anrufe, auch wenn dieser Tab geschlossen ist.',
  // Erläuterung des "Push-Abonnement"-Konzepts (re #23c).
  'settings.notifications.pushSubscriptionHint':
    'Push-Benachrichtigungen werden vom Browser zugestellt, auch wenn dieser Tab geschlossen ist.',
  'settings.notifications.pushEnabling': 'Wird aktiviert…',
  'settings.notifications.pushEnable': 'Benachrichtigungen aktivieren',
  'settings.notifications.forgetAllLabel': 'Alle Abonnements verwerfen',
  'settings.notifications.forgetAllHint':
    'Entfernt alle Benachrichtigungs-Abonnements für Ihr Konto. Nützlich beim Außerbetriebnehmen eines Geräts.',
  'settings.notifications.forgetAllButton': 'Alle Benachrichtigungs-Abonnements verwerfen',
  'settings.notifications.unavailable':
    'Push-Benachrichtigungen sind auf diesem Server nicht verfügbar.',

  // ── Einstellungen: Datenschutz (re #97) ──────────────────────────────
  'settings.privacy.externalImagesLabel': 'Externe Bilder',
  'settings.privacy.externalImagesAria': 'Laden externer Bilder',
  'settings.privacy.externalImages.never': 'Nie',
  'settings.privacy.externalImages.perSender': 'Pro Absender',
  'settings.privacy.externalImages.always': 'Immer',
  'settings.privacy.externalImagesHint':
    'Externe Bilder können als Lesebestätigungen dienen. {neverEm} blockiert sie standardmäßig; {perSenderEm} lädt nur von Absendern, die Sie freigegeben haben.',
  'settings.privacy.allowedSendersHeading': 'Freigegebene Absender',
  'settings.privacy.allowedSendersEmpty':
    'Noch keine Absender freigegeben. Verwenden Sie "Immer von <Absender>" im Lesebereich, um einen hinzuzufügen.',
  'settings.privacy.autocompleteHeading': 'Autovervollständigungs-Verlauf',
  'settings.privacy.seenAddressesLabel': 'Kürzlich verwendete Adressen merken',
  'settings.privacy.seenAddressesHint':
    'Herold merkt sich pro Konto die Adressen, mit denen Sie korrespondiert haben, um die Empfänger-Autovervollständigung zu ergänzen. Wenn Sie dies deaktivieren, wird der Verlauf sofort gelöscht und es werden keine neuen Einträge mehr hinzugefügt.',
  // Status der Bildverarbeitung (REQ-EXTIMG-BG-32).
  'settings.privacy.imageProcessing.heading': 'Bildverarbeitung',
  'settings.privacy.imageProcessing.pending':
    '{count} Nachricht wartet auf die Internalisierung externer Bilder.',
  'settings.privacy.imageProcessing.pending.other':
    '{count} Nachrichten warten auf die Internalisierung externer Bilder.',
  'settings.privacy.imageProcessing.asOf': 'Stand: {time}.',

  // ── Einstellungen: Über (re #97) ─────────────────────────────────────
  'settings.about.heroldVersion': 'Herold-Version',
  'settings.about.jmapApiUrl': 'JMAP-API-URL',
  'settings.about.eventSourceUrl': 'EventSource-URL',
  'settings.about.sessionState': 'Sitzungsstatus',
  'settings.about.capabilitiesHeading': 'Server-Funktionen',
  'settings.about.noSession': 'Keine Sitzung.',

  // ── Einstellungen: Navigation (re #97) ───────────────────────────────
  'settings.sectionsAria': 'Einstellungs-Bereiche',

  // ── Identitäts-Bearbeitungsformulare (re #97) ────────────────────────
  'settings.identity.signatureLabel': 'Signatur (reiner Text)',
  'settings.identity.signatureSaved': 'Signatur gespeichert',
  'settings.identity.signatureNoAccount': 'Kein Mail-Konto in dieser Sitzung',

  // ── Abwesenheits-Formular (re #97) ───────────────────────────────────
  'settings.vacation.loadFailed': 'Abwesenheits-Antwort konnte nicht geladen werden',
  'settings.vacation.noAccount': 'Kein Mail-Konto in dieser Sitzung',
  'settings.vacation.saveFailed': 'Speichern fehlgeschlagen',
  'settings.vacation.saveFailedReason': 'Speichern fehlgeschlagen: {reason}',
  'settings.vacation.enabled': 'Abwesenheits-Auto-Antwort aktiviert',
  'settings.vacation.disabled': 'Abwesenheits-Auto-Antwort deaktiviert',
  'settings.vacation.autoReply': 'Auto-Antwort',
  'settings.vacation.activeFrom': 'Aktiv ab',
  'settings.vacation.activeFromHint': 'Leer lassen, um sofort beim Aktivieren zu starten.',
  'settings.vacation.activeUntil': 'Aktiv bis',
  'settings.vacation.activeUntilHint': 'Leer lassen für kein Ablaufdatum.',
  'settings.vacation.subject': 'Betreff',
  'settings.vacation.subjectPlaceholder': 'Außer Haus',
  'settings.vacation.body': 'Nachricht',

  // ── Sicherheits-Formular (re #97) ────────────────────────────────────
  'settings.security.loadingSession': 'Sitzung wird geladen...',
  'settings.security.loadingAria': 'Sicherheits-Einstellungen werden geladen',
  'settings.security.intro':
    'Auf dieser Seite verwalten Sie die Anmeldedaten und die Zwei-Faktor-Einstellungen Ihres Kontos. Verwenden Sie sie, um Ihr Passwort zu ändern oder eine TOTP-Authenticator-App für die Zwei-Faktor-Authentifizierung einzurichten.',
  'settings.security.introHint':
    'Die Zwei-Faktor-Authentifizierung fügt beim Anmelden einen zweiten Verifikationsschritt hinzu. Wenn aktiviert, wird zusätzlich zum Passwort die Authenticator-App benötigt. Zum Deaktivieren ist das aktuelle Passwort erforderlich.',
  'settings.security.changePassword': 'Passwort ändern',
  'settings.security.currentPassword': 'Aktuelles Passwort',
  'settings.security.newPassword': 'Neues Passwort',
  'settings.security.confirmNewPassword': 'Neues Passwort bestätigen',
  'settings.security.changePwSubmit': 'Passwort ändern',
  'settings.security.passwordMismatch': 'Die neuen Passwörter stimmen nicht überein.',
  'settings.security.passwordTooShort': 'Das neue Passwort muss mindestens 12 Zeichen lang sein.',
  'settings.security.sessionNotReady': 'Sitzung noch nicht bereit. Bitte neu laden.',
  'settings.security.passwordChanged': 'Passwort geändert.',
  'settings.security.currentPasswordWrong': 'Das aktuelle Passwort ist falsch.',
  'settings.security.twoFactorHeading': 'Zwei-Faktor-Authentifizierung',
  'settings.security.twoFactorEnabled': 'Zwei-Faktor-Authentifizierung ist aktiviert.',
  'settings.security.twoFactorDisabled': 'Zwei-Faktor-Authentifizierung ist nicht aktiviert.',
  'settings.security.disable2faLabel': 'Aktuelles Passwort zum Deaktivieren von 2FA',
  'settings.security.disabling': 'Wird deaktiviert...',
  'settings.security.disable2fa': '2FA deaktivieren',
  'settings.security.disable2faTitle': 'Zwei-Faktor-Authentifizierung deaktivieren?',
  'settings.security.disable2faMessage': 'Dies verringert die Sicherheit Ihres Kontos.',
  'settings.security.disable2faConfirm': 'Deaktivieren',
  'settings.security.twoFactorDisabledToast': 'Zwei-Faktor-Authentifizierung deaktiviert.',
  'settings.security.starting': 'Wird gestartet...',
  'settings.security.enable2fa': 'Zwei-Faktor-Authentifizierung aktivieren',
  'settings.security.scanHint':
    'Scannen Sie den QR-Code mit Ihrer Authenticator-App und geben Sie dann den 6-stelligen Code zur Bestätigung ein.',
  'settings.security.qrAriaLabel': 'TOTP-QR-Code',
  'settings.security.manualEntryKey': 'Schlüssel zur manuellen Eingabe',
  'settings.security.totpSecretAria': 'TOTP-Geheimnis',
  'settings.security.provisioningUri': 'Provisioning-URI',
  'settings.security.provisioningUriAria': 'TOTP-Provisioning-URI',
  'settings.security.codePlaceholder': '6-stelliger Code',
  'settings.security.codeAria': 'Authenticator-Code',
  'settings.security.confirming': 'Wird bestätigt...',
  'settings.security.confirmEnroll': 'Bestätigen',
  'settings.security.twoFactorEnabledToast': 'Zwei-Faktor-Authentifizierung aktiviert.',
  'settings.security.oidc.heading': 'Anmeldedienste',
  'settings.security.oidc.intro':
    'Verknüpfen Sie Ihr Konto mit einem externen Anmeldedienst, um sich darüber bei Herold anzumelden. Ihr Passwort funktioniert weiterhin. Mail-Programme (IMAP/SMTP) verwenden weiterhin Ihr Passwort oder App-Passwörter.',
  'settings.security.oidc.linked': 'Verknüpft',
  'settings.security.oidc.linkedAs': 'Verknüpft als {account}',
  'settings.security.oidc.notLinked': 'Nicht verknüpft',
  'settings.security.oidc.link': 'Verknüpfen',
  'settings.security.oidc.redirecting': 'Weiterleitung...',
  'settings.security.oidc.unlink': 'Verknüpfung lösen',
  'settings.security.oidc.unlinkTitle': 'Verknüpfung mit {name} lösen?',
  'settings.security.oidc.unlinkMessage': 'Sie können sich dann nicht mehr über {name} anmelden.',
  'settings.security.oidc.unlinkedToast': 'Verknüpfung mit {name} gelöst.',
  'settings.security.oidc.outcome.linked': 'Ihr Konto ist jetzt verknüpft. Sie können sich über den Anbieter anmelden.',
  'settings.security.oidc.outcome.already_linked':
    'Dieses Konto beim Anbieter ist bereits mit einem Herold-Konto verknüpft, oder Ihr Konto ist bereits mit diesem Anbieter verknüpft.',
  'settings.security.oidc.outcome.expired': 'Die Verknüpfung hat zu lange gedauert oder wurde bereits abgeschlossen. Bitte versuchen Sie es erneut.',
  'settings.security.oidc.outcome.browser_mismatch':
    'Die Verknüpfung wurde in einem anderen Browser oder Tab begonnen. Bitte starten Sie sie hier erneut.',
  'settings.security.oidc.outcome.cancelled': 'Die Verknüpfung wurde beim Anbieter abgebrochen.',
  'settings.security.oidc.outcome.failed': 'Die Verknüpfung ist fehlgeschlagen. Bitte versuchen Sie es erneut.',

  // ── API-Schlüssel-Formular (re #97) ──────────────────────────────────
  'settings.apiKeys.intro1':
    'Mit API-Schlüsseln können sich Skripte und externe Programme über {bearer} bei diesem Konto authentifizieren. Sie sind optional -- nichts in der Web-Suite benötigt einen. Erstellen Sie nur dann einen Schlüssel, wenn Sie JMAP oder die REST-API von außerhalb des Browsers ansprechen möchten.',
  'settings.apiKeys.intro2':
    'Jeder Schlüssel hat einen festen Berechtigungsumfang: Beschränken Sie ihn auf die kleinste Menge an Berechtigungen, die das Skript tatsächlich benötigt (z. B. {mailSend} für einen ausgehenden Bot). Schlüssel werden nur ein einziges Mal beim Erstellen angezeigt -- kopieren Sie sie dann; sie können später nicht abgerufen werden.',
  'settings.apiKeys.copyNow': 'Kopieren Sie diesen Schlüssel jetzt. Er wird nicht erneut angezeigt.',
  'settings.apiKeys.newKeyAria': 'Neuer API-Schlüssel',
  'settings.apiKeys.savedKey': 'Ich habe diesen Schlüssel gespeichert',
  'settings.apiKeys.heading.new': 'Neuer API-Schlüssel',
  'settings.apiKeys.label': 'Bezeichnung',
  'settings.apiKeys.labelPlaceholder': 'z. B. mein-skript',
  'settings.apiKeys.scopes': 'Berechtigungen',
  'settings.apiKeys.scopesHint':
    'Wählen Sie die Berechtigungen aus, die dieser Schlüssel gewährt. Leer lassen für nur mail.send (Standard).',
  'settings.apiKeys.creating': 'Wird erstellt...',
  'settings.apiKeys.create': 'Schlüssel erstellen',
  'settings.apiKeys.createNew': 'Neuen Schlüssel erstellen',
  'settings.apiKeys.loadingAria': 'API-Schlüssel werden geladen',
  'settings.apiKeys.empty': 'Noch keine API-Schlüssel.',
  'settings.apiKeys.createdAt': 'Erstellt {date}',
  'settings.apiKeys.lastUsed': 'Zuletzt verwendet {date}',
  'settings.apiKeys.neverUsed': 'Zuletzt verwendet: nie',
  'settings.apiKeys.revoke': 'Widerrufen',
  'settings.apiKeys.revokeTitle': 'Diesen API-Schlüssel widerrufen?',
  'settings.apiKeys.revokeMessage':
    'Anwendungen, die ihn verwenden, funktionieren danach sofort nicht mehr.',
  'settings.apiKeys.revoked': 'API-Schlüssel widerrufen.',
  'settings.apiKeys.scope.endUser': 'Endbenutzer',
  'settings.apiKeys.scope.mailSend': 'Mail: senden',
  'settings.apiKeys.scope.mailReceive': 'Mail: empfangen',
  'settings.apiKeys.scope.chatRead': 'Chat: lesen',
  'settings.apiKeys.scope.chatWrite': 'Chat: schreiben',
  'settings.apiKeys.scope.calRead': 'Kalender: lesen',
  'settings.apiKeys.scope.calWrite': 'Kalender: schreiben',
  'settings.apiKeys.scope.contactsRead': 'Kontakte: lesen',
  'settings.apiKeys.scope.contactsWrite': 'Kontakte: schreiben',

  // ── Einstellungen: aktive Anmeldedaten (REQ-AS-30..34, issue #224) ──
  // Vereint Sitzungen, Gerätetoken und OAuth2-Berechtigungen für
  // Drittanwendungen in einer Ansicht, basierend auf
  // GET/DELETE /api/v1/auth/credentials.
  'settings.credentials.heading': 'Aktive Anmeldedaten',
  'settings.credentials.empty': 'Keine aktiven Anmeldedaten gefunden.',
  'settings.credentials.loadingAria': 'Anmeldedaten werden geladen',
  'settings.credentials.unknownDevice': 'Unbekanntes Gerät',
  'settings.credentials.group.sessions': 'Browser-Sitzungen',
  'settings.credentials.group.deviceTokens': 'Gerätetoken',
  'settings.credentials.group.oauthGrants': 'Verbundene Anwendungen',
  'settings.credentials.kind.session': 'Sitzung',
  'settings.credentials.kind.deviceToken': 'Gerätetoken',
  'settings.credentials.kind.oauth2Grant': 'Verbundene Anwendung',
  'settings.credentials.thisSession': 'Diese Sitzung',
  'settings.credentials.ip': 'IP-Adresse',
  'settings.credentials.createdAt': 'Erstellt',
  'settings.credentials.lastUsed': 'Zuletzt verwendet',
  'settings.credentials.never': 'nie',
  'settings.credentials.expiresAt': 'Läuft ab',
  'settings.credentials.revoke': 'Widerrufen',
  'settings.credentials.signOut': 'Abmelden',
  'settings.credentials.revokeAllSessions': 'Alle anderen Sitzungen abmelden',
  'settings.credentials.revokeConfirm':
    '„{name}“ widerrufen? Anwendungen, die sie verwenden, funktionieren danach sofort nicht mehr.',
  'settings.credentials.revokeAllSessionsConfirm':
    'Alle anderen Sitzungen abmelden? Diese werden sofort beendet.',
  'settings.credentials.signOutConfirm': 'Diese Sitzung abmelden? Sie werden sofort abgemeldet.',
  'settings.credentials.revoked': 'Anmeldedaten widerrufen.',
  'settings.credentials.allSessionsRevoked': 'Alle anderen Sitzungen wurden abgemeldet.',
  'settings.credentials.error': 'Anmeldedaten konnten nicht geladen werden.',
  'settings.credentials.revokeError': 'Anmeldedaten konnten nicht widerrufen werden.',

  // ── Diagnose-Formular (re #97) ───────────────────────────────────────
  'settings.diagnostics.saveError': 'Einstellung konnte nicht gespeichert werden.',

  // ── Anmeldung (re #97) ───────────────────────────────────────────────
  'login.email': 'E-Mail-Adresse',
  'login.password': 'Passwort',
  'login.totpCode': 'Authenticator-Code',
  'login.totpPlaceholder': '6-stelliger Code',
  'login.totpWrongCode': 'Ungültiger Code. Bitte erneut versuchen.',
  'login.signingIn': 'Anmeldung läuft...',
  'login.signIn': 'Anmelden',
  'login.signInFailed': 'Anmeldung fehlgeschlagen.',
  'login.oidc.or': 'oder',
  'login.oidc.signInWith': 'Mit {name} anmelden',
  'login.oidc.redirecting': 'Weiterleitung...',
  'login.oidc.redirectingTo': 'Weiterleitung zu {name}...',
  'login.oidc.usePassword': 'Stattdessen mit Passwort anmelden',
  'login.oidc.error.not_linked':
    'Dieses Konto beim Anmeldedienst ist mit keinem Herold-Konto verknüpft. Melden Sie sich mit Ihrem Passwort an und verknüpfen Sie es unter Einstellungen > Sicherheit.',
  'login.oidc.error.expired': 'Die Anmeldung hat zu lange gedauert oder wurde bereits verwendet. Bitte versuchen Sie es erneut.',
  'login.oidc.error.browser_mismatch':
    'Die Anmeldung wurde in einem anderen Browser oder Tab begonnen. Bitte starten Sie sie hier erneut.',
  'login.oidc.error.cancelled': 'Die Anmeldung beim Anbieter wurde abgebrochen.',
  'login.oidc.error.failed': 'Die Anmeldung über den Anbieter ist fehlgeschlagen. Bitte versuchen Sie es erneut.',
  'login.fieldsRequired': 'Bitte E-Mail-Adresse und Passwort eingeben.',
  'login.sessionExpired': 'Ihre Sitzung ist abgelaufen. Bitte melden Sie sich erneut an.',
  'login.sessionRevoked': 'Ihre Sitzung wurde auf einem anderen Gerät beendet. Bitte melden Sie sich erneut an.',

  // ── Chat-Ansicht (re #97) ────────────────────────────────────────────
  'chat.unavailable': 'Chat ist auf diesem Server nicht konfiguriert',
  'chat.startVideoCall': 'Videoanruf starten',
  'chat.callButton': 'Anrufen',
  'chat.unknownCaller': 'Unbekannter Anrufer',
  'chat.selectConversation': 'Wählen Sie eine Unterhaltung, um zu chatten',

  // ── Chat-Oberfläche (re #97) ─────────────────────────────────────────
  // ChatCompose
  'chat.composeAria': 'Chat verfassen',
  'chat.composeEditorAria': 'Nachrichteneditor',
  'chat.send': 'Nachricht senden',
  // MessageList
  'chat.reactions': 'Reaktionen',
  'chat.addReaction': 'Reaktion hinzufügen',
  'chat.newMessages': 'Neue Nachrichten',
  // VideoCall
  'chat.videoCall': 'Videoanruf',
  'chat.remoteVideo': 'Gegenseite',
  'chat.yourCamera': 'Ihre Kamera',
  'chat.callControls': 'Anrufsteuerung',
  'chat.hangUp': 'Auflegen',
  // IncomingCall
  'chat.incomingVideoCall': 'Eingehender Videoanruf',
  'chat.acceptCall': 'Anruf annehmen',
  'chat.declineCall': 'Anruf ablehnen',
  // ChatOverlayHost
  'chat.windows': 'Chat-Fenster',
  // SidebarChats
  'chat.loadingConversations': 'Unterhaltungen werden geladen',
  'chat.discardChatWith': 'Chat mit {name} verwerfen',

  // ── Kontakt-Ansicht (re #97) ─────────────────────────────────────────
  'contact.view.loading': 'Wird geladen…',
  'contact.view.couldNotLoad': 'Kontakt konnte nicht geladen werden.',
  'contact.view.title': 'Kontakt',
  'contact.view.emailHeading': 'E-Mail',
  'contact.view.phoneHeading': 'Telefon',

  // ── Kontaktliste / App (re #169, REQ-CONT-10..26) ────────────────────
  'contacts.list.title': 'Kontakte',
  'contacts.list.ariaLabel': 'Kontakte',
  'contacts.list.searchLabel': 'Kontakte suchen',
  'contacts.list.searchPlaceholder': 'Suchen…',
  'contacts.list.sortLabel': 'Sortierung',
  'contacts.list.sort.displayName': 'Name',
  'contacts.list.sort.created': 'Zuletzt erstellt',
  'contacts.list.sort.updated': 'Zuletzt geändert',
  'contacts.list.bookLabel': 'Adressbuch',
  'contacts.list.allContacts': 'Alle Kontakte',
  'contacts.list.loading': 'Kontakte werden geladen…',
  'contacts.list.loadingMore': 'Weitere Kontakte werden geladen…',
  'contacts.list.loadError': 'Kontakte konnten nicht geladen werden.',
  'contacts.list.empty': 'Noch keine Kontakte vorhanden.',
  'contacts.list.addContact': 'Kontakt hinzufügen',
  'contacts.list.import': 'Importieren',
  'contacts.list.noMatch': 'Keine Kontakte für "{query}" gefunden.',
  'contacts.list.clearSearch': 'Suche löschen',
  'contacts.list.createFromSearch': 'Kontakt für "{query}" anlegen',
  'contacts.list.unnamed': '(unbenannt)',
  'contacts.detail.notFound': 'Kontakt nicht gefunden.',
  'contacts.detail.backToDetail': 'Zurück zum Kontakt',
  'contacts.create.placeholder': 'Kontakt erstellen — demnächst verfügbar.',
  'contacts.edit.placeholder': 'Kontakt bearbeiten — demnächst verfügbar.',
  'contacts.unavailable': 'Kontakte sind auf diesem Server nicht verfügbar.',
  'sidebar.contacts': 'Kontakte',

  // ── Kontakt-Detailansicht (re #170, REQ-CONT-30..34) ─────────────────
  'contacts.detail.edit': 'Bearbeiten',
  'contacts.detail.delete': 'Löschen',
  'contacts.detail.export': 'Als vCard exportieren',
  'contacts.detail.allMail': 'Alle Mails mit dieser Person',
  'contacts.detail.merge': 'Duplikate zusammenführen',
  'contacts.detail.deleteConfirm.title': 'Kontakt löschen?',
  'contacts.detail.deleteConfirm.message': 'Dieser Kontakt wird dauerhaft entfernt.',
  'contacts.detail.deleteConfirm.confirm': 'Löschen',
  'contacts.detail.deleteConfirm.cancel': 'Abbrechen',
  'contacts.detail.deleteError': 'Kontakt konnte nicht gelöscht werden.',
  'contacts.detail.deleteReverted': 'Löschen fehlgeschlagen — Kontakt wiederhergestellt.',
  'contacts.detail.section.email': 'E-Mail',
  'contacts.detail.section.phone': 'Telefon',
  'contacts.detail.section.address': 'Adresse',
  'contacts.detail.section.org': 'Organisation',
  'contacts.detail.section.nickname': 'Spitzname',
  'contacts.detail.section.url': 'URL',
  'contacts.detail.section.note': 'Notiz',
  'contacts.detail.section.anniversary': 'Datum',
  'contacts.detail.pref': 'Bevorzugt',
  'contacts.detail.mapLink': 'Karte',
  'contacts.detail.phone.home': 'Privat',
  'contacts.detail.phone.work': 'Arbeit',
  'contacts.detail.phone.mobile': 'Mobil',
  'contacts.detail.phone.fax': 'Fax',
  'contacts.detail.phone.other': 'Sonstige',
  'contacts.detail.email.home': 'Privat',
  'contacts.detail.email.work': 'Arbeit',
  'contacts.detail.email.other': 'Sonstige',
  'contacts.detail.address.home': 'Privat',
  'contacts.detail.address.work': 'Arbeit',
  'contacts.detail.address.other': 'Sonstige',
  'contacts.detail.anniversary.birth': 'Geburtstag',
  'contacts.detail.anniversary.wedding': 'Jahrestag',
  'contacts.detail.title.title': 'Titel',
  'contacts.detail.title.role': 'Rolle',

  // ── Kontakt bearbeiten / erstellen (re #170, REQ-CONT-40..52) ────────
  'contacts.edit.title.create': 'Neuer Kontakt',
  'contacts.edit.title.edit': 'Kontakt bearbeiten',
  'contacts.edit.save': 'Speichern',
  'contacts.edit.saving': 'Wird gespeichert…',
  'contacts.edit.cancel': 'Abbrechen',
  'contacts.edit.saveSuccess': 'Kontakt gespeichert.',
  'contacts.edit.saveError': 'Kontakt konnte nicht gespeichert werden.',
  'contacts.edit.discardGuard.title': 'Änderungen verwerfen?',
  'contacts.edit.discardGuard.message': 'Sie haben nicht gespeicherte Änderungen.',
  'contacts.edit.discardGuard.confirm': 'Verwerfen',
  'contacts.edit.discardGuard.cancel': 'Weiter bearbeiten',
  'contacts.edit.autosaveBlocked': 'Nicht gespeichert — bitte markiertes Feld korrigieren.',
  'contacts.edit.section.name': 'Name',
  'contacts.edit.section.email': 'E-Mail',
  'contacts.edit.section.phone': 'Telefon',
  'contacts.edit.section.address': 'Adresse',
  'contacts.edit.section.org': 'Organisation',
  'contacts.edit.section.title': 'Titel / Rolle',
  'contacts.edit.section.nickname': 'Spitzname',
  'contacts.edit.section.url': 'URL',
  'contacts.edit.section.note': 'Notiz',
  'contacts.edit.section.anniversary': 'Wichtiges Datum',
  'contacts.edit.addEmail': 'E-Mail hinzufügen',
  'contacts.edit.addPhone': 'Telefon hinzufügen',
  'contacts.edit.addAddress': 'Adresse hinzufügen',
  'contacts.edit.addOrg': 'Organisation hinzufügen',
  'contacts.edit.addTitle': 'Titel hinzufügen',
  'contacts.edit.addNickname': 'Spitzname hinzufügen',
  'contacts.edit.addUrl': 'URL hinzufügen',
  'contacts.edit.addNote': 'Notiz hinzufügen',
  'contacts.edit.addAnniversary': 'Datum hinzufügen',
  'contacts.edit.removeEntry': 'Entfernen',
  'contacts.edit.name.given': 'Vorname',
  'contacts.edit.name.surname': 'Nachname',
  'contacts.edit.name.full': 'Anzeigename (überschreiben)',
  'contacts.edit.name.more': 'Weitere Namensfelder',
  'contacts.edit.name.less': 'Weniger Namensfelder',
  'contacts.edit.name.middle': 'Zweiter Vorname',
  'contacts.edit.name.prefix': 'Präfix (z. B. Dr.)',
  'contacts.edit.name.suffix': 'Suffix (z. B. Jr.)',
  'contacts.edit.name.credential': 'Titel (z. B. PhD)',
  'contacts.edit.email.address': 'E-Mail-Adresse',
  'contacts.edit.email.label': 'Bezeichnung',
  'contacts.edit.email.pref': 'Bevorzugt',
  'contacts.edit.email.context.home': 'Privat',
  'contacts.edit.email.context.work': 'Arbeit',
  'contacts.edit.email.context.other': 'Sonstige',
  'contacts.edit.phone.number': 'Telefonnummer',
  'contacts.edit.phone.label': 'Bezeichnung',
  'contacts.edit.phone.pref': 'Bevorzugt',
  'contacts.edit.phone.context.home': 'Privat',
  'contacts.edit.phone.context.work': 'Arbeit',
  'contacts.edit.phone.context.other': 'Sonstige',
  'contacts.edit.phone.feature.voice': 'Sprache',
  'contacts.edit.phone.feature.cell': 'Mobil',
  'contacts.edit.phone.feature.fax': 'Fax',
  'contacts.edit.phone.feature.text': 'SMS',
  'contacts.edit.phone.feature.video': 'Video',
  'contacts.edit.address.street': 'Straße',
  'contacts.edit.address.locality': 'Stadt',
  'contacts.edit.address.region': 'Bundesland / Region',
  'contacts.edit.address.postcode': 'Postleitzahl',
  'contacts.edit.address.country': 'Land',
  'contacts.edit.address.countryCode': 'Länderkürzel',
  'contacts.edit.address.full': 'Vollständige Adresse (überschreiben)',
  'contacts.edit.address.pref': 'Bevorzugt',
  'contacts.edit.address.context.home': 'Privat',
  'contacts.edit.address.context.work': 'Arbeit',
  'contacts.edit.address.context.other': 'Sonstige',
  'contacts.edit.org.name': 'Organisationsname',
  'contacts.edit.org.unit': 'Abteilung',
  'contacts.edit.org.addUnit': 'Abteilung hinzufügen',
  'contacts.edit.title.name': 'Titel',
  'contacts.edit.title.kind.title': 'Titel',
  'contacts.edit.title.kind.role': 'Rolle',
  'contacts.edit.title.org': 'Organisation',
  'contacts.edit.nickname.name': 'Spitzname',
  'contacts.edit.url.uri': 'URL',
  'contacts.edit.url.kind': 'Typ',
  'contacts.edit.url.label': 'Bezeichnung',
  'contacts.edit.note.text': 'Notiz',
  'contacts.edit.anniversary.kind': 'Typ',
  'contacts.edit.anniversary.kind.birth': 'Geburtstag',
  'contacts.edit.anniversary.kind.wedding': 'Jahrestag',
  'contacts.edit.anniversary.kind.other': 'Sonstiges',
  'contacts.edit.anniversary.year': 'Jahr (optional)',
  'contacts.edit.anniversary.month': 'Monat',
  'contacts.edit.anniversary.day': 'Tag',
  'contacts.edit.kind.label': 'Kontakttyp',
  'contacts.edit.kind.individual': 'Person',
  'contacts.edit.kind.group': 'Gruppe',
  'contacts.edit.kind.org': 'Organisation',
  'contacts.edit.kind.location': 'Ort',
  'contacts.edit.validation.empty': 'Ein Kontakt muss mindestens einen Namen, eine E-Mail-Adresse oder eine Telefonnummer haben.',
  'contacts.edit.validation.emailBad': 'Keine gültige E-Mail-Adresse.',
  'contacts.edit.validation.multiPref': 'Es kann höchstens ein Eintrag bevorzugt sein.',

  // ── Kontakte → Foto (REQ-CONT-60..63) ──────────────────────────────
  'contacts.edit.section.photo': 'Foto',
  'contacts.edit.photo.changeLabel': 'Foto ändern – klicken oder Bild ablegen',
  'contacts.edit.photo.changeHint': 'Ändern',
  'contacts.edit.photo.dropHint': 'Bild hierher ziehen',
  'contacts.edit.photo.previewAlt': 'Fotovorschau',
  'contacts.edit.photo.remove': 'Foto entfernen',
  'contacts.edit.photo.removeLabel': 'Kontaktfoto entfernen',
  'contacts.edit.photo.restore': 'Wiederherstellen',
  'contacts.edit.photo.cropError': 'Bild konnte nicht zugeschnitten werden. Bitte eine andere Datei verwenden.',
  'contacts.edit.photo.uploadError': 'Foto konnte nicht hochgeladen werden.',
  'contacts.edit.photo.tooBig': 'Foto muss kleiner als 10 MiB sein.',
  'contacts.edit.photo.badType': 'Nicht unterstütztes Bildformat. Bitte JPEG, PNG, GIF, WebP oder AVIF verwenden.',

  // ── Kontakte → Gruppen (REQ-CONT-71..72) ───────────────────────────
  'contacts.list.scopeGroups': 'Gruppen',
  'contacts.list.scopeBooks': 'Adressbücher',
  'contacts.list.newGroup': 'Neue Gruppe',
  'contacts.list.renameGroup': 'Umbenennen',
  'contacts.list.deleteGroup': 'Gruppe löschen',
  'contacts.groups.createDialog.title': 'Neue Gruppe',
  'contacts.groups.createDialog.label': 'Gruppenname',
  'contacts.groups.createDialog.placeholder': 'z. B. Familie, Arbeit…',
  'contacts.groups.createDialog.confirm': 'Erstellen',
  'contacts.groups.createDialog.cancel': 'Abbrechen',
  'contacts.groups.renameDialog.title': 'Gruppe umbenennen',
  'contacts.groups.renameDialog.label': 'Neuer Name',
  'contacts.groups.renameDialog.confirm': 'Umbenennen',
  'contacts.groups.renameDialog.cancel': 'Abbrechen',
  'contacts.groups.deleteDialog.title': 'Gruppe löschen?',
  'contacts.groups.deleteDialog.message': 'Die Gruppe „{name}" wird entfernt. Die Kontakte in der Gruppe werden nicht gelöscht.',
  'contacts.groups.deleteDialog.confirm': 'Gruppe löschen',
  'contacts.groups.deleteDialog.cancel': 'Abbrechen',
  'contacts.groups.createError': 'Gruppe konnte nicht erstellt werden.',
  'contacts.groups.deleteError': 'Gruppe konnte nicht gelöscht werden.',
  'contacts.groups.renameError': 'Gruppe konnte nicht umbenannt werden.',
  'contacts.groups.memberError': 'Gruppenzugehörigkeit konnte nicht geändert werden.',
  'contacts.detail.section.groups': 'Gruppen',
  'contacts.detail.groups.removeFromGroup': 'Aus „{name}" entfernen',
  'contacts.detail.groups.addToGroup': 'Zur Gruppe hinzufügen',

  // ── Kontakte → Duplikatserkennung und Zusammenführung (REQ-CONT-90..94) ──
  'contacts.duplicates.title': 'Duplikate prüfen',
  'contacts.duplicates.loading': 'Duplikate werden gesucht…',
  'contacts.duplicates.empty': 'Keine doppelten Kontakte gefunden.',
  'contacts.duplicates.reason.email': 'Gleiche E-Mail-Adresse',
  'contacts.duplicates.reason.phone': 'Gleiche Telefonnummer',
  'contacts.duplicates.reason.name': 'Ähnlicher Name',
  'contacts.duplicates.merge': 'Zusammenführen',
  'contacts.duplicates.dismiss': 'Keine Duplikate',
  'contacts.duplicates.back': 'Zurück',
  'contacts.duplicates.error': 'Duplikate konnten nicht gesucht werden.',
  'contacts.duplicates.ariaLabel': 'Mögliche Duplikate',
  'contacts.duplicates.loadingMore': 'Weitere Duplikate werden geladen…',
  'contacts.duplicates.matchEmail': 'Gleiche E-Mail',
  'contacts.duplicates.matchPhone': 'Gleiches Telefon',
  'contacts.duplicates.matchName': 'Ähnlicher Name wie',
  'contacts.duplicates.mergeConfirm.title': '{n} Kontakte zusammenführen?',
  'contacts.duplicates.mergeConfirm.message':
    'Für jede vollständig ausgewählte Dublettengruppe wird ein zusammengeführter Kontakt erstellt; die übrigen Kontakte der Gruppe werden endgültig entfernt.',
  'contacts.duplicates.mergeSuccess': '{n} Dublettengruppen wurden zusammengeführt.',
  'contacts.duplicates.mergeSkipped':
    '{n} ausgewählte Kontakte wurden übersprungen (keine vollständig ausgewählte Gruppe).',
  'contacts.duplicates.mergeError': 'Zusammenführen fehlgeschlagen.',
  'contacts.merge.title': 'Kontakte zusammenführen',
  'contacts.merge.chosenName': 'Zu verwendender Name',
  'contacts.merge.chosenPhoto': 'Zu verwendendes Foto',
  'contacts.merge.noPhoto': 'Kein Foto',
  'contacts.merge.emailsHeading': 'Zu behaltende E-Mail-Adressen',
  'contacts.merge.phonesHeading': 'Zu behaltende Telefonnummern',
  'contacts.merge.addressesHeading': 'Zu behaltende Adressen',
  'contacts.merge.from': 'von {name}',
  'contacts.merge.survivorLabel': 'ID dieses Kontakts beibehalten',
  'contacts.merge.confirm': 'Zusammenführen',
  'contacts.merge.cancel': 'Abbrechen',
  'contacts.merge.merging': 'Wird zusammengeführt…',
  'contacts.merge.success': 'Kontakte zusammengeführt.',
  'contacts.merge.error': 'Kontakte konnten nicht zusammengeführt werden.',
  'contacts.merge.noSelection': 'Mindestens eine E-Mail-Adresse oder einen Namen auswählen.',
  'contacts.list.duplicates': 'Duplikate prüfen',
  'contacts.list.export': 'Exportieren',

  // ── Kontakte: Import und Export (REQ-CONT-80..83) ────────────────────
  'contacts.import.title': 'Kontakte importieren',
  'contacts.import.pickFile': '.vcf-Datei auswählen',
  'contacts.import.dropHint': '.vcf-Datei hier ablegen oder klicken zum Auswählen',
  'contacts.import.uploading': 'Wird hochgeladen…',
  'contacts.import.processing': 'Kontakte werden verarbeitet…',
  'contacts.import.cancel': 'Abbrechen',
  'contacts.import.back': 'Zurück',
  'contacts.import.done': 'Import abgeschlossen',
  'contacts.import.summary.created': '{n} Kontakt erstellt',
  'contacts.import.summary.created_many': '{n} Kontakte erstellt',
  'contacts.import.summary.skipped': '{n} Kontakt bereits aktuell (übersprungen)',
  'contacts.import.summary.skipped_many': '{n} Kontakte bereits aktuell (übersprungen)',
  'contacts.import.summary.failed': '{n} Karte fehlgeschlagen',
  'contacts.import.summary.failed_many': '{n} Karten fehlgeschlagen',
  'contacts.import.summary.noResults': 'Keine Kontakte in der Datei gefunden.',
  'contacts.import.failedReason': 'Grund: {reason}',
  'contacts.import.failedCard': 'Karte {n}',
  'contacts.import.conflicts.heading': 'Konflikte',
  'contacts.import.conflicts.matchedWith': 'Stimmt überein mit vorhandenem Kontakt: {name}',
  'contacts.import.conflicts.fieldChanged': '{field}: {existing} → {incoming}',
  'contacts.import.duplicates.heading': 'Mögliche Duplikate',
  'contacts.import.duplicates.merge': 'Zusammenführen',
  'contacts.import.duplicates.skip': 'Löschen (überspringen)',
  'contacts.import.duplicates.keep': 'Beide behalten',
  'contacts.import.duplicates.deleting': 'Wird gelöscht…',
  'contacts.import.duplicates.deleted': 'Gelöscht',
  'contacts.import.error.tooLarge': 'Datei ist zu groß für den Import.',
  'contacts.import.error.upload': 'Datei konnte nicht hochgeladen werden.',
  'contacts.import.error.import': 'Import fehlgeschlagen.',
  'contacts.export.error': 'Kontakte konnten nicht exportiert werden.',
  'contacts.export.exporting': 'Wird exportiert…',
  'contacts.export.warnings.heading': 'Export-Warnungen',
  'contacts.export.warnings.text': '{n} Eigenschaft konnte nicht im vCard-Format dargestellt werden.',
  'contacts.export.warnings.text_many': '{n} Eigenschaften konnten nicht im vCard-Format dargestellt werden.',
  'contacts.export.warnings.dismiss': 'Schließen',

  // ── Kontakte: Mehrfachauswahl und Sammelaktionen (re #191) ───────────
  'contacts.list.selectRowAria': 'Kontakt auswählen',
  'contacts.bulk.deleteConfirm.titleOne': 'Kontakt löschen?',
  'contacts.bulk.deleteConfirm.titleMany': '{n} Kontakte löschen?',
  'contacts.bulk.deleteConfirm.messageOne': 'Dieser Kontakt wird endgültig entfernt.',
  'contacts.bulk.deleteConfirm.messageMany': 'Diese {n} Kontakte werden endgültig entfernt.',
  'contacts.bulk.deleteConfirm.confirm': 'Löschen',
  'contacts.bulk.deleteConfirm.cancel': 'Abbrechen',
  'contacts.bulk.deleteError': '{n} der ausgewählten Kontakte konnten nicht gelöscht werden.',
  'contacts.bulk.exportError': 'Die ausgewählten Kontakte konnten nicht exportiert werden.',

  // ── Kontakte: Auswahl aller Treffer (re #221) ─────────────────────────
  'contacts.select.allPageSelected': 'Alle {count} geladenen Kontakte sind ausgewählt.',
  'contacts.select.selectAllMatching': 'Alle {total} passenden Kontakte auswählen',
  'contacts.select.wholeSetActive': 'Alle {total} passenden Kontakte sind ausgewählt.',
  'contacts.select.clearWholeSet': 'Nur geladene Kontakte auswählen',

  // ── Einstellungen → Adress-Tags (re #30, REQ-SET-TAG-01..21) ───────
  'settings.taggedAddresses': 'Adress-Tags',
  'settings.taggedAddresses.heading': 'Adress-Tags',
  'settings.taggedAddresses.intro':
    'Mit Adress-Tags können Sie Varianten Ihrer Adresse vergeben – z. B. alice+amazon@example.local – und Antworten automatisch in Ordner einsortieren lassen. Beim Öffnen einer Nachricht an eine getaggte Variante bietet die Suite an, einen Filter einzurichten.',
  'settings.taggedAddresses.unavailable':
    'Dieser Server unterstützt die Adress-Tag-Funktion nicht.',
  'settings.taggedAddresses.loading': 'Filter werden geladen…',
  'settings.taggedAddresses.refresh': 'Aktualisieren',
  'settings.taggedAddresses.filtersHeading': 'Filter',
  'settings.taggedAddresses.empty':
    'Noch keine Adress-Tag-Filter. Öffnen Sie eine Nachricht an eine getaggte Variante Ihrer Adresse, um einen Filter einzurichten.',
  'settings.taggedAddresses.addFilter': 'Filter hinzufügen',
  'settings.taggedAddresses.col.address': 'Adresse',
  'settings.taggedAddresses.col.action': 'Aktion',
  'settings.taggedAddresses.col.label': 'Label',
  'settings.taggedAddresses.col.created': 'Angelegt',
  'settings.taggedAddresses.col.dismissedAt': 'Abgelehnt',
  'settings.taggedAddresses.col.actions': 'Aktionen',
  'settings.taggedAddresses.action.label': 'Als {label} kennzeichnen',
  'settings.taggedAddresses.action.labelArchive': 'Als {label} kennzeichnen + archivieren',
  'settings.taggedAddresses.action.labelArchiveRead':
    'Als {label} kennzeichnen + archivieren + als gelesen markieren',
  'settings.taggedAddresses.row.edit': 'Bearbeiten',
  'settings.taggedAddresses.row.delete': 'Löschen',
  'settings.taggedAddresses.row.convert': 'In Sieve umwandeln',
  'settings.taggedAddresses.row.editAria': 'Filter für {address} bearbeiten',
  'settings.taggedAddresses.row.deleteAria': 'Filter für {address} löschen',
  'settings.taggedAddresses.row.convertAria': 'Filter für {address} in Sieve umwandeln',
  'settings.taggedAddresses.capNotice': '{used} von {cap} Filterplätzen belegt',
  'settings.taggedAddresses.capReached':
    'Sie haben das Konto-Limit von {cap} Filtern erreicht. Bitte einen bestehenden Filter löschen oder in Sieve umwandeln.',
  'settings.taggedAddresses.dismissalsHeading': 'Abgelehnte Suffixe',
  'settings.taggedAddresses.dismissalsIntro':
    'Getaggte Varianten, deren Banner Sie ignoriert haben. Reaktivieren Sie eine Zeile, um beim nächsten Eingang erneut nach einem Filter gefragt zu werden.',
  'settings.taggedAddresses.dismissalsEmpty': 'Keine abgelehnten Suffixe.',
  'settings.taggedAddresses.dismissalsCount': '{count} abgelehnt',
  'settings.taggedAddresses.dismissalsToggle': 'Abgelehnte Suffixe anzeigen',
  'settings.taggedAddresses.dismissalsCapNotice': '{used} von {cap} Ablehnungs-Plätzen belegt',
  'settings.taggedAddresses.row.undismiss': 'Wieder anbieten',
  'settings.taggedAddresses.row.undismissAria': 'Banner für {address} wieder anbieten',
  'settings.taggedAddresses.dialog.titleAdd': 'Adress-Tag-Filter hinzufügen',
  'settings.taggedAddresses.dialog.titleEdit': 'Adress-Tag-Filter bearbeiten',
  'settings.taggedAddresses.dialog.identity': 'Basis-Identität',
  'settings.taggedAddresses.dialog.identityHint':
    'Mail an {address} mit einem +Suffix wird von diesem Filter abgefangen.',
  'settings.taggedAddresses.dialog.suffix': 'Suffix (nach dem +)',
  'settings.taggedAddresses.dialog.suffixHint':
    'Nur Kleinbuchstaben, kein @ und keine Leerzeichen. Der Server normalisiert die Schreibweise beim Speichern.',
  'settings.taggedAddresses.dialog.suffixPlaceholder': 'amazon',
  'settings.taggedAddresses.dialog.action': 'Aktion',
  'settings.taggedAddresses.dialog.actionLabel': 'Label anwenden',
  'settings.taggedAddresses.dialog.actionLabelArchive': 'Label anwenden und archivieren',
  'settings.taggedAddresses.dialog.actionLabelArchiveRead':
    'Label anwenden, archivieren und als gelesen markieren',
  'settings.taggedAddresses.dialog.labelName': 'Label-Name',
  'settings.taggedAddresses.dialog.labelNameHint':
    'Passende Nachrichten landen in dem angegebenen Label.',
  'settings.taggedAddresses.dialog.labelPlaceholder': 'Shopping',
  'settings.taggedAddresses.dialog.cancel': 'Abbrechen',
  'settings.taggedAddresses.dialog.save': 'Filter speichern',
  'settings.taggedAddresses.dialog.create': 'Filter erstellen',
  'settings.taggedAddresses.dialog.saving': 'Wird gespeichert…',
  'settings.taggedAddresses.dialog.noVerifiedIdentities':
    'Sie haben keine verifizierten Identitäten. Bitte verifizieren Sie eine Identität im Konto-Bereich, bevor Sie Adress-Tag-Filter anlegen.',
  'settings.taggedAddresses.confirmDelete.title': 'Filter löschen',
  'settings.taggedAddresses.confirmDelete.body':
    'Mail an {address} nicht mehr automatisch sortieren? Künftige Mails landen ganz normal im Posteingang. Bereits einsortierte Mails bleiben unverändert.',
  'settings.taggedAddresses.confirmDelete.confirm': 'Filter löschen',
  'settings.taggedAddresses.confirmDelete.cancel': 'Filter behalten',
  'settings.taggedAddresses.confirmConvert.title': 'In Sieve umwandeln',
  'settings.taggedAddresses.confirmConvert.body':
    'Den Filter für {address} in ein Sieve-Skriptfragment umwandeln? Dies ist eine Einbahnstraße: die verwaltete Filterzeile verschwindet und eine entsprechende Sieve-Regel wird in Ihr Skript eingefügt.',
  'settings.taggedAddresses.confirmConvert.confirm': 'In Sieve umwandeln',
  'settings.taggedAddresses.confirmConvert.cancel': 'Verwaltet lassen',
  'settings.taggedAddresses.toast.created': 'Filter angelegt.',
  'settings.taggedAddresses.toast.updated': 'Filter aktualisiert.',
  'settings.taggedAddresses.toast.deleted': 'Filter gelöscht.',
  'settings.taggedAddresses.toast.converted':
    'Filter in Ihr Sieve-Skript übernommen. Bearbeiten Sie es unter Einstellungen → Mail → Sieve.',
  'settings.taggedAddresses.toast.undismissed': 'Banner für {address} wieder aktiviert.',
  'settings.taggedAddresses.toast.failed': 'Aktion fehlgeschlagen: {error}',
  'settings.taggedAddresses.error.suffixEmpty': 'Das Suffix darf nicht leer sein.',
  'settings.taggedAddresses.error.suffixTooLong': 'Das Suffix darf höchstens 64 Bytes lang sein.',
  'settings.taggedAddresses.error.suffixWhitespace':
    'Das Suffix darf keine Leerzeichen enthalten.',
  'settings.taggedAddresses.error.suffixForbidden':
    'Das Suffix darf keine Steuerzeichen und kein @ enthalten.',
  'settings.taggedAddresses.error.labelEmpty': 'Der Label-Name darf nicht leer sein.',
  'settings.taggedAddresses.error.labelTooLong':
    'Der Label-Name darf höchstens 255 Bytes lang sein.',

  // auth (AuthGate.svelte)
  'auth.error.unreachable': 'Server nicht erreichbar.',
  'auth.retry': 'Wiederholen',
  'auth.connecting': 'Verbinde…',

  // app banners (App.svelte)
  'app.push.text': 'Benachrichtigungen über neue Mails und Nachrichten aktivieren.',
  'app.push.enable': 'Aktivieren',
  'app.swUpdate.text': 'Eine neue Version ist verfügbar.',
  'app.swUpdate.reload': 'Neu laden',

  // chat conversations (ConversationList.svelte)
  'chat.conversations.loading': 'Unterhaltungen werden geladen…',
  'chat.conversations.failed': 'Unterhaltungen konnten nicht geladen werden',
  'chat.conversations.directMessages': 'Direktnachrichten',
  'chat.conversations.spaces': 'Spaces',
  'chat.conversations.empty': 'Noch keine Unterhaltungen',
  'chat.conversations.ariaLabel': 'Unterhaltungen',
  'chat.conversations.unreadCount': '{count} ungelesen',
  'chat.conversations.presence': 'Präsenz: {status}',

  // chat messages (MessageList.svelte)
  'chat.messages.loading': 'Nachrichten werden geladen…',
  'chat.messages.failed': 'Nachrichten konnten nicht geladen werden',
  'chat.messages.loadEarlier': 'Ältere Nachrichten laden',
  'chat.messages.deleted': 'Nachricht gelöscht',
  'chat.messages.unreadDivider': 'Neu',
  'chat.messages.readReceipt': 'Gelesen',
  'chat.messages.edited': '(bearbeitet)',
  'chat.messages.today': 'Heute',
  'chat.messages.yesterday': 'Gestern',
  'chat.messages.you': 'Sie',
  'chat.messages.member': 'Mitglied',
  'chat.messages.typingOne': '{name} tippt…',
  'chat.messages.typingSomeone': 'Jemand tippt…',
  'chat.messages.typingMany': '{n} Personen tippen…',

  // new chat picker (NewChatPicker.svelte)
  'chat.new.title': 'Chat',
  'chat.new.close': 'Schließen',
  'chat.new.tabDm': 'Direktnachricht',
  'chat.new.tabSpace': 'Space anlegen',
  'chat.new.convType': 'Unterhaltungstyp',
  'chat.new.spaceNameLabel': 'Space-Name',
  'chat.new.spaceNamePlaceholder': 'z.B. Projekt Hermes',
  'chat.new.descriptionLabel': 'Beschreibung (optional)',
  'chat.new.descriptionPlaceholder': 'Wofür ist dieser Space?',
  'chat.new.toLabel': 'An',
  'chat.new.membersLabel': 'Mitglieder',
  'chat.new.recipientSearchLabel': 'Person suchen',
  'chat.new.recipientPlaceholder': 'Name oder E-Mail',
  'chat.new.recipientAddAnother': 'Weitere hinzufügen',
  'chat.new.removeRecipient': '{name} entfernen',
  'chat.new.peopleSuggestions': 'Vorschläge',
  'chat.new.searching': 'Wird gesucht…',
  'chat.new.cancel': 'Abbrechen',
  'chat.new.starting': 'Wird gestartet…',
  'chat.new.startChat': 'Chat starten',
  'chat.new.creating': 'Wird erstellt…',
  'chat.new.createSpace': 'Space anlegen',
  'chat.new.error.notUser': '{address} ist kein Herold-Benutzer auf diesem Server',
  'chat.new.error.startFailed': 'Unterhaltung konnte nicht gestartet werden',
  'chat.new.error.createFailed': 'Space konnte nicht erstellt werden',

  // video call (VideoCall.svelte)
  'chat.call.connecting': 'Verbinde…',
  'chat.call.reconnecting': 'Verbindung unterbrochen — Verbinde neu…',
  'chat.call.failed': 'Verbindung fehlgeschlagen',
  'chat.call.mic': 'Mikrofon',
  'chat.call.micOff': 'Mikrofon aus',
  'chat.call.unmuteMic': 'Mikrofon einschalten (m)',
  'chat.call.muteMic': 'Mikrofon stumm (m)',
  'chat.call.cam': 'Kamera',
  'chat.call.camOff': 'Kamera aus',
  'chat.call.cameraOn': 'Kamera einschalten (v)',
  'chat.call.cameraOff': 'Kamera ausschalten (v)',
  'chat.call.exitFs': 'Vollbild beenden',
  'chat.call.fullscreen': 'Vollbild',
  'chat.call.exitFullscreen': 'Vollbild beenden (f)',
  'chat.call.enterFullscreen': 'Vollbild (f)',
  'chat.call.toast.turnFailed':
    'TURN-Zugangsdaten konnten nicht abgerufen werden — Verbindungsversuch ohne Relay',
  'chat.call.toast.dropped': 'Anruf wegen Verbindungsabbruchs beendet',
  'chat.call.toast.mediaRequired':
    'Für Videoanrufe wird Kamera- und Mikrofon-Zugriff benötigt',
  'chat.call.toast.busy': 'Benutzer ist beschäftigt',
  'chat.call.toast.noAnswer': 'Keine Antwort',

  // LLM inspect modal (LLMInspectModal.svelte)
  'mail.llm.title': 'Nachrichtenklassifizierung',
  'mail.llm.loading': 'Wird geladen…',
  'mail.llm.notClassified':
    'Diese Nachricht wurde nicht klassifiziert. Sie wurde möglicherweise vor ' +
    'der Konfiguration des Klassifizierers zugestellt oder die ' +
    'Klassifizierung ist fehlgeschlagen.',
  'mail.llm.category': 'Kategorie',
  'mail.llm.spamClassification': 'Spam-Klassifizierung',
  'mail.llm.verdict': 'Urteil',
  'mail.llm.assigned': 'Zugewiesen',
  'mail.llm.confidence': 'Konfidenz',
  'mail.llm.reason': 'Begründung',
  'mail.llm.model': 'Modell',
  'mail.llm.classifiedAt': 'Klassifiziert am',
  'mail.llm.prompt': 'Für diese Nachricht verwendeter Prompt',
  'mail.llm.close': 'Schließen',
  'mail.llm.deliveryOverride':
    'Klassifizierer meldete {verdict}, zugestellt durch Ihren Filter "{filterName}".',

  // "Kein Spam"-Dialog (NotSpamDialog.svelte, issue #382, REQ-FLT-16)
  'mail.notSpam.title': 'Kein Spam',
  'mail.notSpam.body': 'Diese Nachricht wird in Ihren Posteingang verschoben.',
  'mail.notSpam.scopeHeading': 'Künftige Post von diesem Absender ebenfalls nicht in Junk einstufen',
  'mail.notSpam.scopeNone': 'Nur diese Nachricht',
  'mail.notSpam.scopeAddress': 'Diese Adresse ({address})',
  'mail.notSpam.scopeDomain': 'Diese Domain ({domain})',
  'mail.notSpam.confirm': 'In Posteingang verschieben',
  'mail.notSpam.moving': 'Wird verschoben…',
  'mail.notSpam.ruleNameAddress': 'Zulassen: {address}',
  'mail.notSpam.ruleNameDomain': 'Zulassen: {domain}',
  'mail.notSpam.ruleCreated': 'Filter erstellt: Post von diesem Absender wird nie in Junk einsortiert',
  'mail.notSpam.ruleUpdated':
    'Zu bestehendem Filter "{name}" hinzugefügt: Post von diesem Absender wird nie in Junk einsortiert',
  'mail.notSpam.ruleReused': 'Post von diesem Absender wird bereits nie in Junk einsortiert (Filter "{name}")',
  'mail.notSpam.error': 'Nachricht konnte nicht in den Posteingang verschoben werden',

  // advanced search panel (AdvancedSearchPanel.svelte)
  'search.advanced.label.from': 'Von',
  'search.advanced.label.to': 'An',
  'search.advanced.label.subject': 'Betreff',
  'search.advanced.label.body': 'Text',
  'search.advanced.label.after': 'Nach',
  'search.advanced.label.before': 'Vor',
  'search.advanced.label.mailbox': 'Postfach',
  'search.advanced.label.shortcuts': 'Schnellauswahl',
  'search.advanced.label.hasAttachment': 'Hat Anhang',
  'search.advanced.label.anyMailbox': 'Alle Postfächer',
  'search.advanced.ariaLabel': 'Erweiterte Suche',
  'search.advanced.clear': 'Löschen',
  'search.advanced.search': 'Suchen',

  // snooze picker (SnoozePicker.svelte + snooze-picker.svelte.ts)
  'mail.snooze.heading': 'Erinnern ab…',
  'mail.snooze.custom': 'Benutzerdefiniert',
  'mail.snooze.button': 'Erinnern',
  'mail.snooze.quickOptions': 'Schnelloptionen',
  'mail.snooze.close': 'Schließen',
  'mail.snooze.tomorrow': 'morgen',
  'mail.snooze.wakeIn': 'Erinnern in',
  'mail.snooze.option.laterToday': 'Später heute',
  'mail.snooze.option.tomorrowMorning': 'Morgen früh',
  'mail.snooze.option.thisWeekend': 'Dieses Wochenende',
  'mail.snooze.option.nextWeek': 'Nächste Woche',

  // help overlay (HelpOverlay.svelte)
  'help.title': 'Tastenkürzel',
  'help.closeAriaLabel': 'Hilfe schließen',
  'help.empty': 'Keine aktiven Tastenkürzel.',

  // reaction confirm modal (ReactionConfirmModal.svelte)
  'mail.reaction.confirmTitle': 'Reaktion an {count} Personen senden?',
  'mail.reaction.confirmBody':
    'Diese Nachricht wurde an eine Mailingliste gesendet. Eine Reaktion ' +
    'sendet eine Reaktions-E-Mail an alle {count} Empfänger.',
  'mail.reaction.dontAsk': 'Für diese Liste nicht mehr fragen',
  'mail.reaction.cancel': 'Abbrechen',
  'mail.reaction.send': 'Reaktion senden',

  // category picker (CategoryPicker.svelte)
  'mail.categoryPicker.ariaLabel': 'In Kategorie verschieben',
  'mail.categoryPicker.heading': 'In Kategorie verschieben',
  'mail.categoryPicker.empty': 'Noch keine Kategorien vorhanden.',
  'mail.categoryPicker.cancel': 'Abbrechen',

  // not found view (NotFoundView.svelte)
  'notFound.heading': 'Nicht gefunden',
  'notFound.lead': 'Keine Ansicht für',
  'notFound.goToInbox': 'Zum Posteingang',

  // label dialog (LabelDialog.svelte)
  'label.dialog.nameLabel': 'Name',
  'label.dialog.colorLabel': 'Farbe',
  'label.dialog.colorAriaLabel': 'Label-Farbe',
  'label.dialog.random': 'Zufällig',

  // identity submission section (IdentitySubmissionSection.svelte)
  'settings.submission.title': 'Externer SMTP-Versand',
  'settings.submission.hint':
    'Standardmäßig werden Mails dieser Identität über die Sendewarteschlange ' +
    'von herold verschickt. Sie können den Versand stattdessen über einen ' +
    'externen SMTP-Server (z.B. Gmail, Microsoft 365 oder ein Unternehmens-' +
    'Relay) leiten.',
  'settings.submission.loadingAriaLabel': 'Übermittlungskonfiguration wird geladen',
  'settings.submission.radioGroup': 'Versandrouting',
  'settings.submission.useThisServer': 'Diesen Server verwenden',
  'settings.submission.recommended': '(empfohlen)',
  'settings.submission.useExternal': 'Externen SMTP-Server verwenden',
  'settings.submission.oauthHint.gmail':
    'Wenn Ihr E-Mail-Konto bei Google gehostet ist, können Sie sich mit Google ' +
    'anmelden, um den Versand automatisch zu konfigurieren.',
  'settings.submission.oauthHint.m365':
    'Wenn Ihr E-Mail-Konto bei Microsoft gehostet ist, können Sie sich mit ' +
    'Microsoft anmelden, um den Versand automatisch zu konfigurieren.',
  'settings.submission.signinGoogle': 'Mit Google anmelden',
  'settings.submission.signinMicrosoft': 'Mit Microsoft anmelden',
  'settings.submission.starting': 'Wird gestartet…',
  'settings.submission.orManual': 'oder Serverdetails manuell eingeben:',
  'settings.submission.fieldHost': 'Host',
  'settings.submission.fieldPort': 'Port',
  'settings.submission.fieldSecurity': 'Sicherheit',
  'settings.submission.securityImplicitTls': 'Implizites TLS (Port 465)',
  'settings.submission.securityStarttls': 'STARTTLS (Port 587)',
  'settings.submission.securityNone': 'Keine (Klartext)',
  'settings.submission.fieldAuthMethod': 'Authentifizierungsmethode',
  'settings.submission.authPassword': 'Passwort / App-spezifisches Passwort',
  'settings.submission.authOauth2': 'OAuth-2.0-Token',
  'settings.submission.fieldUsername': 'Benutzername',
  'settings.submission.fieldPassword': 'Passwort',
  'settings.submission.passwordKeepExisting': '(leer lassen, um bestehendes Passwort zu behalten)',
  'settings.submission.oauth2Hint':
    'Die tokenbasierte OAuth-2.0-Authentifizierung erfordert Access- und ' +
    'Refresh-Token aus einem abgeschlossenen OAuth-Flow. Nutzen Sie die ' +
    'Schaltflächen „Mit Google anmelden" oder „Mit Microsoft anmelden" für ' +
    'einen geführten Flow.',
  'settings.submission.saveAndTest': 'Speichern und Verbindung testen',
  'settings.submission.saving': 'Wird gespeichert und getestet…',
  'settings.submission.removeConfig': 'Externe Konfiguration entfernen',
  'settings.submission.removing': 'Wird entfernt…',
  'settings.submission.oauth2Title':
    'Verwenden Sie die OAuth-Schaltflächen oben, um OAuth 2.0 zu konfigurieren',
  'settings.submission.revertHint':
    'Externer Versand ist derzeit konfiguriert. Um ihn zu entfernen und zur ' +
    'Sendewarteschlange von herold zurückzukehren, erweitern Sie die externe ' +
    'Option und klicken Sie auf „Externe Konfiguration entfernen".',
  'settings.submission.toast.saved': 'Externer Versand gespeichert — Verbindung erfolgreich.',
  'settings.submission.toast.removed': 'Externer Versand entfernt.',
  'settings.submission.passwordServerChangedHint':
    'Server, Port oder Verschlüsselung geändert: Bitte geben Sie das Passwort erneut ein.',
  'settings.submission.error.passwordRequired':
    'Ein Passwort ist erforderlich: Für diese Identität ist keines gespeichert. Bitte geben Sie das Passwort ein.',
  'settings.submission.error.passwordServerChanged':
    'Bitte geben Sie das Passwort erneut ein. Das gespeicherte Passwort wird nur mit dem Server, Port und der Verschlüsselung verwendet, für die es gespeichert wurde.',
  'settings.submission.error.refused':
    'Der Server hat die Einstellungen abgelehnt: {detail}',
  'settings.submission.error.changed':
    'Die Konfiguration wurde während des Verbindungstests geändert. Es wurde nichts gespeichert; bitte prüfen Sie die Einstellungen und speichern Sie erneut.',
  'settings.submission.hostRequired': 'Host ist erforderlich.',
  'settings.submission.confirmRemoveTitle': 'Externe Sendekonfiguration entfernen?',
  'settings.submission.confirmRemoveMessage':
    'Diese Identität wird wieder über die Sendewarteschlange von herold versenden.',
  'settings.submission.confirmRemoveConfirm': 'Entfernen',
  'settings.submission.confirmRemoveCancel': 'Abbrechen',
  'settings.submission.probe.authFailed': 'Authentifizierung fehlgeschlagen',
  'settings.submission.probe.unreachable': 'Server nicht erreichbar',
  'settings.submission.probe.permanent': 'Vom externen Server abgelehnt',
  'settings.submission.probe.transient': 'Vorübergehender Fehler',
  'settings.submission.probe.default': 'Verbindungstest fehlgeschlagen',
  /** Button label for re-testing an existing OAuth2 connection (re #105). */
  'settings.submission.testConnection': 'Verbindung testen',
  /**
   * Description paragraph shown below the manual save+test button explaining
   * that the probe verifies credentials without delivering a message (re #123).
   */
  'settings.submission.saveAndTestHint':
    'Speichert die Zugangsdaten und öffnet eine SMTP-Verbindung, um zu ' +
    'prüfen, ob der Server sie akzeptiert und E-Mails weiterleitet. ' +
    'Es wird keine Nachricht zugestellt — nutzen Sie „Testnachricht senden" ' +
    'oben, um die Zustellung zu prüfen.',
  /** On-demand SMTP probe button that delivers a test message to a chosen recipient (re #113, re #115, re #122). */
  'settings.submission.sendTest': 'Testnachricht senden',
  'settings.submission.sendTestPending': 'Wird gesendet…',
  'settings.submission.sendTestRecipientLabel': 'Empfängeradresse',
  'settings.submission.sendTestConfirm': 'Senden',
  'settings.submission.sendTestOk':
    'Verbindung erfolgreich — eine Testnachricht wurde an {to} gesendet.',
  'settings.submission.sendTestFail': 'Verbindung fehlgeschlagen: {detail}',
  /**
   * Toast shown after returning from a completed OAuth flow (re #105).
   * {provider} is substituted with "Google" or "Microsoft".
   */
  'settings.submission.oauthAuthorized': 'Mit {provider} autorisiert.',
  'settings.submission.oauthError.notConfigured':
    'Der Anbieter {provider} ist auf diesem Server nicht konfiguriert. ' +
    'Verwenden Sie stattdessen die manuelle Eingabe.',
  /**
   * Abschnittshinweis, wenn domain_authoritative false ist (re #74).
   * Ersetzt den optionalen Routing-Hinweis; keine Erwähnung von DKIM/DMARC.
   */
  'settings.submission.foreignDomainHint':
    'Geben Sie die SMTP-Zugangsdaten für diese Adresse ein.',

  // Verbindungstest-Ergebnismodal (re #131 Punkt 2)
  'settings.submission.testModal.testing': 'Verbindung wird geprüft…',
  'settings.submission.testModal.successTitle': 'Verbindung erfolgreich',
  'settings.submission.testModal.successBody':
    'Verbindung zu {host} hergestellt. Eine Testnachricht wurde zur Zustellung an {email} in die Warteschlange eingestellt.',
  'settings.submission.testModal.successBodyNoHost':
    'Verbindung erfolgreich geprüft. Eine Testnachricht wurde zur Zustellung an {email} in die Warteschlange eingestellt.',
  'settings.submission.testModal.probeDescription':
    'Geprüft: TCP-Verbindung, TLS-Handshake, SMTP-Authentifizierung, MAIL FROM/RCPT-Sonde.',
  'settings.submission.testModal.failTitle': 'Verbindungstest fehlgeschlagen',
  'settings.submission.testModal.failBody': 'Die SMTP-Verbindung ist fehlgeschlagen:',
  'settings.submission.testModal.reauthorizeHint':
    'Das OAuth-Token ist möglicherweise abgelaufen oder wurde widerrufen. ' +
    'Starten Sie eine Neu-Autorisierung, um ein neues Token auszustellen.',
  'settings.submission.testModal.reauthorize': 'Neu autorisieren',
  'settings.submission.testModal.close': 'Schließen',
  'settings.submission.testModal.ok': 'OK',
  'settings.submission.testModal.authorizing': 'Autorisierung läuft…',
  'settings.submission.testModal.authorizingHint':
    'Ein Autorisierungsfenster wurde geöffnet. Bitte schließen Sie die Anmeldung dort ab.',
  'settings.submission.testModal.popupBlocked':
    'Das Autorisierungsfenster wurde blockiert. Bitte Pop-ups für diese Seite erlauben und erneut versuchen.',
  'settings.submission.testModal.reauthorizeSuccessTitle': 'Autorisierung erfolgreich',
  'settings.submission.testModal.reauthorizeSuccessBody':
    'Das OAuth-Token wurde erneuert und die SMTP-Verbindung bestätigt.',
  'settings.submission.testModal.reauthorizeFailTitle': 'Autorisierung fehlgeschlagen',
  'settings.submission.testModal.reauthorizeFailBody': 'Autorisierung fehlgeschlagen:',

  // identity import section (IdentityImportSection.svelte)
  'settings.import.sectionTitle': 'Empfang (IMAP-Import)',
  'settings.import.sectionHint':
    'E-Mails aus Ihrem vorgelagerten Posteingang werden nahezu in Echtzeit ' +
    'automatisch in herold importiert. Neue Nachrichten erscheinen innerhalb ' +
    'von Sekunden in Ihren Postfächern. Markierungsänderungen, die Sie in ' +
    'herold vornehmen, werden nach bestem Bemühen an die Quelle übertragen.',
  'settings.import.setupBtn': 'E-Mail-Import einrichten',
  'settings.import.loadingAriaLabel': 'Importkonfiguration wird geladen',
  'settings.import.status.enabled': 'Aktiv',
  'settings.import.status.disabled': 'Pausiert',
  'settings.import.status.errored': 'Fehler',
  'settings.import.status.migrating': 'Migration läuft (vollständige Sicherung)',
  'settings.import.status.migrated': 'Migration abgeschlossen',
  'settings.import.lastSuccess': 'Letzter Abgleich: {date}',
  'settings.import.neverSynced': 'Erster Abgleich ausstehend',
  'settings.import.syncInProgress': 'Abgleich läuft…',
  'settings.import.lastError': 'Letzter Fehler: {error}',
  'settings.import.backfillHorizon': 'Horizont: {horizon}',
  'settings.import.horizonAllLabel': 'alle E-Mails',
  'settings.import.formTitle': 'Import-Einstellungen',
  'settings.import.fieldHost': 'IMAP-Server-Host',
  'settings.import.fieldPort': 'Port',
  'settings.import.fieldTLS': 'Verbindungssicherheit',
  'settings.import.tlsImplicit': 'Implizites TLS (Port 993)',
  'settings.import.tlsStarttls': 'STARTTLS (Port 143)',
  'settings.import.fieldUsername': 'Benutzername (meist Ihre E-Mail-Adresse)',
  'settings.import.fieldAuthMethod': 'Authentifizierungsmethode',
  'settings.import.authPassword': 'Passwort',
  'settings.import.authAppPassword': 'App-spezifisches Passwort',
  'settings.import.authXoauth2': 'OAuth 2.0 (xoauth2)',
  'settings.import.xoauth2Note':
    'OAuth 2.0 erfordert, dass der Betreiber eine OAuth-Anwendung mit dem ' +
    'eingeschränkten IMAP-Bereich registriert hat. Kontaktieren Sie Ihren ' +
    'herold-Administrator.',
  'settings.import.fieldCredential': 'Passwort / Anmeldedaten',
  'settings.import.credentialKeepExisting':
    '(leer lassen, um bestehende Daten zu behalten)',
  'settings.import.credentialRequired': 'Anmeldedaten sind erforderlich.',
  'settings.import.fieldHorizon': 'Rückfüllhorizont (wie weit zurück importieren)',
  'settings.import.horizon30d': '30 Tage',
  'settings.import.horizon90d': '90 Tage',
  'settings.import.horizon1y': '1 Jahr',
  'settings.import.horizonAll': 'Alle E-Mails (kein Limit)',
  'settings.import.horizonCustom': 'Benutzerdefiniertes Datum',
  'settings.import.fieldHorizonDate': 'E-Mails ab diesem Datum importieren',
  // Ausgeschlossene Ordner (re #305)
  'settings.import.fieldExcludedFolders': 'Ausgeschlossene Ordner',
  'settings.import.excludedFoldersHint':
    'Diese Ordner auf dem vorgelagerten Server werden nie synchronisiert. ' +
    'Wird ein bereits synchronisierter Ordner ausgeschlossen, wird er beim ' +
    'nächsten Abgleich aus herold entfernt; Nachrichten, die noch einem ' +
    'anderen Ordner angehören, bleiben erhalten.',
  'settings.import.excludedFolderPlaceholder': 'Ordnername (z. B. Spam)',
  'settings.import.addBtn': 'Hinzufügen',
  'settings.import.excludedFolderEmpty':
    'Geben Sie vor dem Hinzufügen einen Ordnernamen ein.',
  'settings.import.removeExcludedFolderAriaLabel':
    'Ausgeschlossenen Ordner {folder} entfernen',
  'settings.import.excludedFoldersSummary': 'Ausgeschlossene Ordner: {folders}',
  'settings.import.hostRequired': 'Host ist erforderlich.',
  'settings.import.usernameRequired': 'Benutzername ist erforderlich.',
  'settings.import.horizonRequired': 'Ein Rückfüllhorizont ist erforderlich.',
  'settings.import.saving': 'Wird gespeichert…',
  'settings.import.saveBtn': 'Import-Einstellungen speichern',
  'settings.import.cancelBtn': 'Abbrechen',
  'settings.import.toast.saved': 'E-Mail-Import konfiguriert.',
  'settings.import.toast.removed': 'E-Mail-Import entfernt.',
  'settings.import.toast.migrationStarted': 'Vollständige Migration gestartet.',
  'settings.import.migrateBtn': 'Vollständige Migration starten',
  'settings.import.migrateTitle': 'Vollständige Migration vom vorgelagerten Server starten',
  'settings.import.migrateMessage':
    'Hierdurch wird eine vollständige einmalige Sicherung Ihres vorgelagerten ' +
    'Postfachs durchgeführt (alle E-Mails, kein Horizont), und anschließend ' +
    'herold als maßgeblich festgelegt. Die vorgelagerte Verbindung wird nach ' +
    'Abschluss der Sicherung beendet. Alle herold-seitigen Zustände ' +
    '(gelesen/ungelesen, Markierungen, Labels) bleiben erhalten. ' +
    'Dies kann nicht rückgängig gemacht werden.',
  'settings.import.migrateConfirm': 'Migration starten',
  'settings.import.migrateCancel': 'Abbrechen',
  'settings.import.removeBtn': 'E-Mail-Import entfernen',
  'settings.import.removeTitle': 'E-Mail-Importverbindung entfernen?',
  'settings.import.removeKeepTitle': 'Importierte E-Mails behalten',
  'settings.import.removeKeepDesc':
    'Entfernt nur die Verbindung. Bereits importierte E-Mails verbleiben ' +
    'in Ihren Postfächern.',
  'settings.import.removeDeleteTitle': 'Importierte E-Mails ebenfalls löschen',
  'settings.import.removeDeleteDesc':
    'Löscht dauerhaft die {count} über dieses Konto importierten Nachrichten. ' +
    'Dies kann nicht rückgängig gemacht werden und hat keine Auswirkungen auf ' +
    'den vorgelagerten Server.',
  'settings.import.removeDeleteDescUnknown':
    'Löscht dauerhaft alle über dieses Konto importierten Nachrichten. ' +
    'Dies kann nicht rückgängig gemacht werden und hat keine Auswirkungen auf ' +
    'den vorgelagerten Server.',
  'settings.import.removeConfirmKeep': 'Verbindung entfernen (E-Mails behalten)',
  'settings.import.removeConfirmDelete': 'Entfernen und importierte E-Mails löschen',
  'settings.import.removeCancel': 'Abbrechen',
  // Live-Worker-Status-Panel (IdentityImportSection, re #138)
  'settings.import.liveStatus.header': 'Live-Status',
  'settings.import.liveStatus.connected': 'Verbunden',
  'settings.import.liveStatus.disconnected': 'Getrennt',
  'settings.import.liveStatus.phase': 'Phase: {phase}',
  'settings.import.liveStatus.watchMode': 'Überwachungsmodus: {mode}',
  'settings.import.liveStatus.messagesFetched': '{count} Nachrichten in dieser Sitzung abgerufen',
  'settings.import.liveStatus.lastSyncAt': 'Zuletzt synchronisiert: {date}',
  'settings.import.liveStatus.lastError': 'Fehler: {error}',
  'settings.import.liveStatus.noWorker': 'Kein aktiver Worker für dieses Konto',
  'settings.import.liveStatus.refresh': 'Aktualisieren',
  'settings.import.removeIdentityExtended':
    'Diese Identität hat über sie importierte E-Mails. Wählen Sie aus, was mit ' +
    'diesen E-Mails geschehen soll, bevor die Identität entfernt wird.',
  'settings.identityEdit.removeBtn': 'Identität entfernen',
  'settings.identityEdit.removeTitle': '{name} <{email}> entfernen?',
  'settings.identityEdit.removeMessage':
    'Bereits gesendete E-Mails von dieser Identität sind nicht betroffen. ' +
    'Dies kann nicht rückgängig gemacht werden.',
  'settings.identityEdit.removeConfirm': 'Identität entfernen',
  'settings.identityEdit.removeCancel': 'Abbrechen',
  'settings.identityEdit.removed': 'Identität {email} entfernt',
  'settings.identityEdit.removeFailed': 'Identität konnte nicht entfernt werden',

  // "Identität trennen" (Issue #212, REQ-MAIL-SUB-01/07)
  'settings.identityEdit.separateHeading': 'Konto trennen',
  'settings.identityEdit.separateHint':
    'Verschiebt diese Identität in ein eigenes Konto mit eigenen ' +
    'Postfächern, Filtern und Benachrichtigungen. Sie wechseln über das ' +
    'Konto-Menü dorthin; es teilt sich dann nicht mehr Ihren primären ' +
    'Posteingang.',
  'settings.identityEdit.separateBtn': 'Diese Identität trennen',
  'settings.identityEdit.separateTitle': '{name} <{email}> trennen?',
  'settings.identityEdit.separateMessage':
    'Diese Identität hat noch keine E-Mails zu verschieben. Sie erhält ' +
    'sofort ein eigenes Konto.',
  'settings.identityEdit.separateMessageWithCount':
    '{count} Nachricht(en) werden in das neue Konto verschoben. E-Mails ' +
    'werden nie gleichzeitig in beiden Konten angezeigt; ein Neustart ' +
    'während der Verschiebung setzt sie fort und schließt sie ab.',
  'settings.identityEdit.separateConfirm': 'Identität trennen',
  'settings.identityEdit.separateCancel': 'Abbrechen',
  'settings.identityEdit.separated': '{email} in ein eigenes Konto getrennt',
  'settings.identityEdit.separateFailed': 'Identität konnte nicht getrennt werden',
  'settings.identityEdit.separateUnverified':
    'Bitte zuerst diese Adresse bestätigen, dann die Identität trennen',

  // Bereich "Konten" in den Einstellungen (Issue #212, REQ-MAIL-SUB-01)
  'settings.accounts.hint':
    'Identitäten, die Sie in ein eigenes Konto getrennt haben. Wechseln ' +
    'Sie über das Konto-Menü dorthin; eine Identität trennen Sie über ' +
    'ihre Bearbeitungsseite in der Konto-Liste oben.',
  'settings.accounts.empty': 'Noch keine getrennten Konten.',
  'settings.accounts.stateMigrating': 'E-Mails werden verschoben...',
  'settings.accounts.stateSeparated': 'Getrennt',
  'settings.accounts.progress': '{moved} von {total} Nachrichten verschoben',
  'settings.accounts.settings': 'Servereinstellungen',
  'settings.accounts.back': 'Zurück zu den Konten',
  'settings.accounts.notFound': 'Dieses getrennte Konto wurde nicht gefunden.',
  'settings.accounts.loadFailed': 'Das Konto konnte nicht geladen werden: {error}',
  'settings.accounts.lastSync': 'Letzte Synchronisierung',
  'settings.accounts.lastSyncNever': 'Nie',
  'settings.accounts.pause': 'Pausieren',
  'settings.accounts.resume': 'Fortsetzen',
  'settings.accounts.remove': 'Entfernen',
  'settings.accounts.removeTitle': '{name} als getrenntes Konto entfernen?',
  'settings.accounts.removeMessage':
    'Dies beendet die Trennung; die Identität kehrt in die ' +
    'Absenderadressen-Liste zurück. Im nächsten Schritt wählen Sie, ob ' +
    'ihre E-Mails mitkommen.',
  'settings.accounts.removeConfirmKeep': 'Weiter',
  'settings.accounts.purgeTitle': 'Was soll mit den E-Mails geschehen?',
  'settings.accounts.purgeMessage':
    '"Behalten" verschiebt die E-Mails zurück in Ihr primäres Konto. ' +
    '"Löschen" entfernt sie endgültig; dies kann nicht rückgängig ' +
    'gemacht werden.',
  'settings.accounts.purgeConfirm': 'E-Mails löschen',
  'settings.accounts.purgeCancel': 'E-Mails behalten',
  'settings.accounts.removed': '{name} ist kein getrenntes Konto mehr',
  'settings.accounts.actionFailed': 'Konto konnte nicht aktualisiert werden',

  // shared files form (SharedFilesForm.svelte)
  'settings.sharedFiles.hint':
    'Dateien, die Sie als Links freigegeben haben. Aktive Freigaben können jederzeit widerrufen werden. Download-Zähler aktualisieren sich beim Laden dieser Seite.',
  'settings.sharedFiles.quotaLabel': 'Freigegebener Speicher',
  'settings.sharedFiles.quotaUsed': '{used} von {max} verwendet',
  'settings.sharedFiles.filterLabel': 'Filter',
  'settings.sharedFiles.filterAll': 'Alle',
  'settings.sharedFiles.filterActive': 'Aktiv',
  'settings.sharedFiles.filterPending': 'Ausstehend',
  'settings.sharedFiles.filterRevoked': 'Widerrufen',
  'settings.sharedFiles.sortLabel': 'Sortieren nach',
  'settings.sharedFiles.sortCreated': 'Erstellt (neueste zuerst)',
  'settings.sharedFiles.sortExpiry': 'Ablauf (früheste zuerst)',
  'settings.sharedFiles.refresh': 'Aktualisieren',
  'settings.sharedFiles.refreshAriaLabel': 'Freigegebene Dateien aktualisieren',
  'settings.sharedFiles.loading': 'Wird geladen…',
  'settings.sharedFiles.loadingFiles': 'Freigegebene Dateien werden geladen…',
  'settings.sharedFiles.emptyAll': 'Keine freigegebenen Dateien.',
  'settings.sharedFiles.emptyFilter': 'Keine {filter} Freigaben.',
  'settings.sharedFiles.listAriaLabel': 'Freigegebene Dateien',
  'settings.sharedFiles.sharedIn': 'Geteilt in',
  'settings.sharedFiles.to': ' — an ',
  'settings.sharedFiles.openMessage': 'Ursprungsnachricht öffnen: {subject}',
  'settings.sharedFiles.noSubject': '(kein Betreff)',
  'settings.sharedFiles.created': 'Erstellt {date}',
  'settings.sharedFiles.passwordProtected': 'Passwortgeschützt',
  'settings.sharedFiles.lockBadge': 'Schloss',
  'settings.sharedFiles.copyLink': 'Link kopieren',
  'settings.sharedFiles.copyLinkAria': 'Link für {name} kopieren',
  'settings.sharedFiles.copied': 'Kopiert!',
  'settings.sharedFiles.revoke': 'Widerrufen',
  'settings.sharedFiles.revokeAria': '{name} widerrufen',
  'settings.sharedFiles.revoking': 'Wird widerrufen…',
  'settings.sharedFiles.pendingNote': 'Warte auf Versand der Nachricht',
  'settings.sharedFiles.retry': 'Wiederholen',
  'settings.sharedFiles.toast.revoked': '"{name}" widerrufen.',
  'settings.sharedFiles.toast.couldNotLoad': 'Geteilte Dateien konnten nicht geladen werden',
  'settings.sharedFiles.toast.couldNotCopy': 'Link konnte nicht kopiert werden',
  'settings.sharedFiles.toast.couldNotRevoke': 'Freigabe konnte nicht widerrufen werden',
  'settings.sharedFiles.toast.couldNotOpen': 'Nachricht konnte nicht geöffnet werden',
  'settings.sharedFiles.toast.noAccount': 'Kein E-Mail-Konto verfügbar',
  'settings.sharedFiles.toast.messageGone': 'Diese Nachricht existiert nicht mehr',
  'settings.sharedFiles.expiry.expired': 'Abgelaufen',
  'settings.sharedFiles.expiry.lessThanHour': 'Läuft in weniger als einer Stunde ab',
  'settings.sharedFiles.expiry.hour': 'Läuft in {n} Stunde ab',
  'settings.sharedFiles.expiry.hours': 'Läuft in {n} Stunden ab',
  'settings.sharedFiles.expiry.tomorrow': 'Läuft morgen ab',
  'settings.sharedFiles.expiry.days': 'Läuft in {n} Tagen ab',
  'settings.sharedFiles.expiry.on': 'Läuft am {date} ab',
  'settings.sharedFiles.stateTitle': 'Status: {state}',
  'settings.sharedFiles.downloads.one': '{count} Download',
  'settings.sharedFiles.downloads.other': '{count} Downloads',
  'settings.sharedFiles.ofMax': 'von {max} max.',
  'settings.sharedFiles.lastAt': 'zuletzt {date}',
  'settings.sharedFiles.confirmRevoke.title': 'Diesen freigegebenen Link widerrufen?',
  'settings.sharedFiles.confirmRevoke.message':
    '"{name}" — bereits gesendete Nachrichten mit diesem Link zeigen dann einen toten Link.',
  'settings.sharedFiles.confirmRevoke.confirm': 'Widerrufen',
  'settings.sharedFiles.confirmRevoke.cancel': 'Abbrechen',

  // ── TOTP step-up (REQ-AS-20..27, re #79) ───────────────────────────────
  'stepup.title': 'Identität bestätigen',
  'stepup.prompt': 'Identität bestätigen, um fortzufahren — Authentifizierungscode eingeben.',
  'stepup.code.label': 'Authentifizierungscode',
  'stepup.code.placeholder': '6-stelliger Code',
  'stepup.confirm': 'Bestätigen',
  'stepup.cancel': 'Abbrechen',
  'stepup.error.incorrect': 'Falscher Code — bitte erneut versuchen.',
  'stepup.error.lockout': 'Zu viele Versuche. Erneut versuchen in {remaining}.',
  'stepup.enroll.prompt':
    'Für den Admin-Zugang ist Zwei-Faktor-Authentifizierung erforderlich. TOTP jetzt einrichten?',
  'stepup.enroll.setup': 'Jetzt einrichten',
  'stepup.cancelled': 'Aktion abgebrochen — Authentifizierung erforderlich.',
  'stepup.provider.confirm': 'Mit {name} bestätigen',
  'stepup.provider.body': 'Bestätigen Sie, dass Sie es sind, um fortzufahren.',
  'stepup.provider.waiting': 'Warte auf die Bestätigung im anderen Fenster.',
  'stepup.provider.orCode': 'Oder den Code aus der Authenticator-App eingeben',
  'stepup.provider.returned': 'Bestätigt. Bitte speichern Sie erneut. Ist das Formular geschlossen, öffnen Sie es; Ihre Eingaben werden wieder eingesetzt.',
  'stepup.provider.reason.cancelled': 'Die Bestätigung wurde beim Anbieter abgebrochen.',
  'stepup.provider.reason.expired': 'Die Bestätigung hat zu lange gedauert und ist abgelaufen. Versuchen Sie es erneut.',
  'stepup.provider.reason.browser_mismatch': 'Die Bestätigung ist nicht in diesem Browser angekommen. Versuchen Sie es erneut.',
  'stepup.provider.reason.session_mismatch': 'Die Bestätigung gehört zu einer anderen Sitzung. Versuchen Sie es erneut.',
  'stepup.provider.reason.provider_disabled': 'Dieser Anbieter zählt nicht mehr als zweiter Faktor. Wenden Sie sich an Ihre Administration.',
  'stepup.provider.reason.provider_error': 'Der Anbieter hat einen Fehler gemeldet. Versuchen Sie es erneut.',
  'stepup.provider.reason.wrong_account': 'Sie haben beim Anbieter mit einem anderen Konto bestätigt. Melden Sie sich dort mit dem Konto an, das mit Ihrem verknüpft ist.',
  'stepup.provider.reason.not_fresh': 'Der Anbieter hat eine frühere Anmeldung wiederverwendet. Melden Sie sich beim Anbieter erneut an.',
  'stepup.provider.reason.weak_method': 'Melden Sie sich beim Anbieter erneut mit Ihrem Passkey an. Ein Einmalcode zählt nicht.',
  'stepup.provider.reason.session_expired': 'Ihre Sitzung ist abgelaufen. Melden Sie sich erneut an.',
  'stepup.provider.reason.rate_limited': 'Zu viele Versuche. Warten Sie einen Moment und versuchen Sie es erneut.',
  'stepup.provider.reason.failed': 'Die Bestätigung ist fehlgeschlagen. Versuchen Sie es erneut.',
  'stepup.provider.reason.window_closed': 'Das Fenster wurde geschlossen, bevor die Bestätigung abgeschlossen war. Versuchen Sie es erneut.',
  'stepup.provider.reason.timeout': 'Es ist keine Bestätigung rechtzeitig angekommen. Versuchen Sie es erneut.',
  'stepup.provider.reason.network': 'Netzwerkfehler. Versuchen Sie es erneut.',
  'stepup.provider.reason.unavailable': 'Mit diesem Konto ist bei diesem Anbieter keine Bestätigung möglich.',
  // ── App-Aktionen (REQ-APPS-01..16) ───────────────────────────────────
  'apps.menuSection': 'App-Aktionen',
  'apps.handoff.title': 'Übergabe an {app}',
  'apps.handoff.message': 'Übergabe an {app}…',
  'apps.popupBlocked':
    'Ihr Browser hat den neuen Tab für {app} blockiert. Erlauben Sie Pop-ups für Herold und versuchen Sie es erneut.',
  'apps.composing': '{app} bereitet eine Antwort vor…',
  'apps.tryAgain': 'Erneut versuchen',
  'apps.error.rejected': '{app}: {text}',
  'apps.error.rejectedNoText': '{app} hat diese Anfrage abgelehnt.',
  'apps.error.unavailable': '{app} ist gerade nicht erreichbar. Versuchen Sie es später erneut.',
  'apps.error.tooLarge': 'Diese Unterhaltung ist zu groß, um sie an {app} zu übergeben.',
  'apps.error.gone': 'Diese Aktion ist nicht mehr verfügbar.',
  'apps.error.badUrl': '{app} hat einen Link geliefert, der sich nicht öffnen lässt.',
  'apps.error.failed': 'Die Übergabe an {app} ist fehlgeschlagen.',

  // Kalendereinladung (iMIP, REQ-CAL-01..51, Issue #574).
  'invite.unreadable': 'Diese Nachricht enthält eine Kalendereinladung, die nicht gelesen werden konnte',
  'invite.downloadRaw': 'Kalenderteil herunterladen',
  'invite.heading.request': 'Du bist eingeladen',
  'invite.heading.publish': 'Kalendertermin',
  'invite.heading.cancel': 'Dieser Termin wurde abgesagt',
  'invite.heading.reply.ACCEPTED': '{who} hat zugesagt',
  'invite.heading.reply.DECLINED': '{who} hat abgesagt',
  'invite.heading.reply.TENTATIVE': '{who} hat vorläufig zugesagt',
  'invite.heading.reply.other': '{who} hat geantwortet',
  'invite.heading.counter': '{who} hat einen anderen Zeitpunkt vorgeschlagen',
  'invite.heading.refresh': '{who} bittet um die aktuelle Fassung dieses Termins',
  'invite.untitled': '(Termin ohne Titel)',
  'invite.when': 'Wann',
  'invite.where': 'Wo',
  'invite.organizer': 'Organisator',
  'invite.recurrence': 'Wiederholt sich',
  'invite.attendees.one': '1 Teilnehmer',
  'invite.attendees.many': '{count} Teilnehmer',
  'invite.attendees.responses': 'Antworten anzeigen',
  'invite.you': 'du',
  'invite.myResponse': 'Deine Antwort: {status}',
  'invite.partstat.NEEDS-ACTION': 'Noch keine Antwort',
  'invite.partstat.ACCEPTED': 'Zugesagt',
  'invite.partstat.TENTATIVE': 'Vorläufig',
  'invite.partstat.DECLINED': 'Abgesagt',
  'invite.partstat.DELEGATED': 'Weitergeleitet',
  'invite.series': 'Die Antwort gilt für die gesamte Serie',
  'invite.occurrence': 'Die Antwort gilt nur für diesen Termin',
  'invite.action.add': 'Zum Kalender hinzufügen',
  'invite.action.adding': 'Wird hinzugefügt ...',
  'invite.action.connectGoogle': 'Google Kalender verbinden',
  'invite.action.googleAdded': 'Google Kalender mit deiner Antwort aktualisiert',
  'invite.action.googleRemoved': 'Aus Google Kalender entfernt',
  'invite.error.google': 'Deine Antwort wurde gesendet, aber Google Kalender konnte nicht aktualisiert werden: {reason}',
  'invite.error.googleConnect': 'Google Kalender konnte nicht verbunden werden: {reason}',
  'invite.error.grant.failed': 'Google Kalender konnte nicht verbunden werden. Bitte versuche es erneut.',
  'invite.error.grant.cancelled': 'Die Verbindung mit Google Kalender wurde abgebrochen.',
  'invite.error.grant.no_refresh_token':
    'Google hat keinen dauerhaften Zugriff erteilt. Bitte verbinde erneut und erlaube den Zugriff, wenn du gefragt wirst.',
  'invite.error.grant.no_account_email':
    'Google hat die E-Mail-Adresse des Kontos nicht übermittelt, die herold zum Hinzufügen von Einladungen braucht. Bitte verbinde erneut und erlaube die Freigabe.',
  'invite.error.grant.unknown': 'Google Kalender konnte nicht verbunden werden ({outcome}). Bitte versuche es erneut.',
  'invite.action.onCalendar': 'In deinem Kalender',
  'invite.action.remove': 'Aus dem Kalender entfernen',
  'invite.action.removing': 'Wird entfernt ...',
  'invite.action.accept': 'Zusagen',
  'invite.action.tentative': 'Vorläufig',
  'invite.action.decline': 'Absagen',
  'invite.sending': 'Antwort wird gesendet ...',
  'invite.sent.ACCEPTED': 'Du hast zugesagt. Die Antwort wurde an den Organisator gesendet.',
  'invite.sent.TENTATIVE': 'Du hast vorläufig zugesagt. Die Antwort wurde an den Organisator gesendet.',
  'invite.sent.DECLINED': 'Du hast abgesagt. Die Antwort wurde an den Organisator gesendet.',
  'invite.error.reply': 'Die Antwort konnte nicht gesendet werden: {reason}',
  'invite.error.add': 'Der Termin konnte nicht zum Kalender hinzugefügt werden: {reason}',
  'invite.error.remove': 'Der Termin konnte nicht aus dem Kalender entfernt werden: {reason}',
  'invite.error.noOrganizer': 'Diese Einladung nennt keinen Organisator, an den geantwortet werden könnte.',
  'invite.footer.noCalendar':
    'Dieser Server stellt keinen Kalender bereit; Antworten werden gesendet, der Termin wird aber nirgends gespeichert.',
  'invite.reply.subject.ACCEPTED': 'Zugesagt: {summary}',
  'invite.reply.subject.TENTATIVE': 'Vorläufig zugesagt: {summary}',
  'invite.reply.subject.DECLINED': 'Abgesagt: {summary}',
  'invite.reply.body.ACCEPTED': '{name} hat die Einladung angenommen: {summary}',
  'invite.reply.body.TENTATIVE': '{name} hat die Einladung vorläufig angenommen: {summary}',
  'invite.reply.body.DECLINED': '{name} hat die Einladung abgelehnt: {summary}',
  'invite.rrule.custom': 'Eigene Wiederholung - siehe Nachricht',
  'invite.rrule.daily': 'Täglich',
  'invite.rrule.dailyN': 'Alle {n} Tage',
  'invite.rrule.weekly': 'Wöchentlich',
  'invite.rrule.weeklyN': 'Alle {n} Wochen',
  'invite.rrule.weeklyOn': 'Wöchentlich am {days}',
  'invite.rrule.weeklyNOn': 'Alle {n} Wochen am {days}',
  'invite.rrule.weekdayPlural': '{weekday}',
  'invite.rrule.monthly': 'Monatlich',
  'invite.rrule.monthlyN': 'Alle {n} Monate',
  'invite.rrule.monthlyDay': 'Monatlich am {day}. Tag',
  'invite.rrule.monthlyNDay': 'Alle {n} Monate am {day}. Tag',
  'invite.rrule.monthlyNth': 'Monatlich am {nth} {weekday}',
  'invite.rrule.monthlyNNth': 'Alle {n} Monate am {nth} {weekday}',
  'invite.rrule.yearly': 'Jährlich',
  'invite.rrule.yearlyN': 'Alle {n} Jahre',
  'invite.rrule.until': '{base} bis {date}',
  'invite.rrule.count': '{base}, {n} Mal',
  'invite.nth.1': 'ersten',
  'invite.nth.2': 'zweiten',
  'invite.nth.3': 'dritten',
  'invite.nth.4': 'vierten',
  'invite.nth.5': 'fünften',
  'invite.nth.-1': 'letzten',
  'invite.nth.-2': 'vorletzten',
  'externalAccounts.title': 'Anmeldung abgelehnt',
  'externalAccounts.subAccount': 'Getrenntes Konto {name}: {message}',
  'externalAccounts.subAccountOwn': 'Getrenntes Konto {message}',
  'externalAccounts.calendar': '{provider} Kalender {account}: Termine werden nicht mehr importiert.',
  'externalAccounts.smtp': '{account}: Der Versand über den externen Mailserver ist unterbrochen.',
  'externalAccounts.imap': '{account}: Es werden keine Nachrichten mehr importiert.',
  'externalAccounts.reconnect': 'Neu verbinden',
  'externalAccounts.enterPassword': 'Neues Passwort eingeben',
  'externalAccounts.notFound':
    'Dieses externe Konto wurde nicht gefunden. Es wurde möglicherweise entfernt oder gehört einem anderen Benutzer.',
  'externalAccounts.toSettings':
    'Kontoeinstellungen öffnen',
  'externalAccounts.opening':
    'Kontoeinstellungen werden geöffnet ...',
  'externalAccounts.loadFailed':
    'Das externe Konto konnte nicht geladen werden: {error}',
  'externalAccounts.imapOutcome.connected':
    'Der Nachrichtenimport ist wieder verbunden.',
  'externalAccounts.imapOutcome.cancelled':
    'Neuverbindung abgebrochen. Der Nachrichtenimport bleibt angehalten.',
  'externalAccounts.imapOutcome.expired':
    'Die Neuverbindung hat zu lange gedauert und ist abgelaufen. Bitte starten Sie sie erneut.',
  'externalAccounts.imapOutcome.removed':
    'Dieser Nachrichtenimport existiert nicht mehr.',
  'externalAccounts.imapOutcome.noRefreshToken':
    'Der Anbieter hat keinen dauerhaften Zugriff erteilt. Bitte verbinden Sie neu und erlauben Sie den Offline-Zugriff.',
  'externalAccounts.imapOutcome.signinRefused':
    'Der Mailserver hat die Anmeldung abgelehnt. Prüfen Sie, ob Sie das Konto gewählt haben, das dieser Import liest.',
  'externalAccounts.imapOutcome.serverUnreachable':
    'Der Mailserver war nicht erreichbar. Bitte versuchen Sie es später erneut.',
  'externalAccounts.imapOutcome.failed':
    'Der Nachrichtenimport konnte nicht neu verbunden werden.',
  'settings.import.reconnect': 'Neu verbinden',
  'settings.submission.reconnect': 'Neu verbinden',
  'externalAccounts.repairFailed': 'Die Neuverbindung konnte nicht gestartet werden: {error}',
  'settings.import.fieldRefreshToken': 'Refresh-Token',
  'settings.security.secondFactorRefused.totp': 'Nicht deaktiviert. Administratoren brauchen einen zweiten Faktor, und diese Konten hätten dann keinen: {accounts}. Verknüpfen Sie zuerst einen Anmeldeanbieter, der als zweiter Faktor zählt, oder entziehen Sie die Administratorrolle.',
  'settings.security.secondFactorRefused.change': 'Nicht geändert. Administratoren brauchen einen zweiten Faktor, und diese Konten hätten dann keinen: {accounts}. Richten Sie für sie zuerst TOTP ein oder entziehen Sie ihnen die Administratorrolle und versuchen Sie es dann erneut.',
  'settings.submission.testModal.openWindow': 'Anmeldefenster öffnen',
} as const;
