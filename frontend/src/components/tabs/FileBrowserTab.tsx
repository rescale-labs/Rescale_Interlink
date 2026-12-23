import { useCallback, useState, useMemo } from 'react'
import {
  ArrowUpTrayIcon,
  ArrowDownTrayIcon,
  ArrowUturnLeftIcon,
  TrashIcon,
  ExclamationTriangleIcon,
} from '@heroicons/react/24/outline'
import { LocalBrowser, RemoteBrowser } from '../widgets'
import { useFileBrowserStore, useTransferStore, selectRemoteDestination } from '../../stores'
import * as App from '../../../wailsjs/go/wailsapp/App'
import { wailsapp } from '../../../wailsjs/go/models'
import { useTabNavigation } from '../../App'

interface ConfirmDialogProps {
  isOpen: boolean
  title: string
  message: string
  confirmText: string
  isDanger?: boolean
  warning?: string
  children?: React.ReactNode
  onConfirm: () => void
  onCancel: () => void
}

function ConfirmDialog({
  isOpen,
  title,
  message,
  confirmText,
  isDanger = false,
  warning,
  children,
  onConfirm,
  onCancel,
}: ConfirmDialogProps) {
  if (!isOpen) return null

  return (
    <div className="fixed inset-0 bg-black/50 flex items-center justify-center z-50">
      <div className="bg-white dark:bg-gray-800 rounded-lg shadow-lg p-4 w-96 max-w-[90vw]">
        <h3 className="text-lg font-medium mb-2">{title}</h3>
        <p className="text-sm text-gray-600 dark:text-gray-400 mb-4 whitespace-pre-line">
          {message}
        </p>
        {warning && (
          <div className="flex items-start gap-2 p-2 mb-4 bg-yellow-50 dark:bg-yellow-900/20 border border-yellow-200 dark:border-yellow-800 rounded text-sm text-yellow-700 dark:text-yellow-400">
            <ExclamationTriangleIcon className="w-5 h-5 flex-shrink-0 mt-0.5" />
            <span>{warning}</span>
          </div>
        )}
        {children}
        <div className="flex justify-end gap-2">
          <button
            onClick={onCancel}
            className="px-4 py-2 text-sm text-gray-600 dark:text-gray-400 hover:bg-gray-100 dark:hover:bg-gray-700 rounded"
          >
            Cancel
          </button>
          <button
            onClick={onConfirm}
            className={`px-4 py-2 text-sm text-white rounded ${
              isDanger
                ? 'bg-red-500 hover:bg-red-600'
                : 'bg-blue-500 hover:bg-blue-600'
            }`}
          >
            {confirmText}
          </button>
        </div>
      </div>
    </div>
  )
}

interface ErrorDialogProps {
  isOpen: boolean
  title: string
  message: string
  onClose: () => void
}

function ErrorDialog({ isOpen, title, message, onClose }: ErrorDialogProps) {
  if (!isOpen) return null

  return (
    <div className="fixed inset-0 bg-black/50 flex items-center justify-center z-50">
      <div className="bg-white dark:bg-gray-800 rounded-lg shadow-lg p-4 w-[450px] max-w-[90vw]">
        <div className="flex items-start gap-3 mb-4">
          <div className="p-2 bg-red-100 dark:bg-red-900/30 rounded-full">
            <ExclamationTriangleIcon className="w-6 h-6 text-red-600 dark:text-red-400" />
          </div>
          <div className="min-w-0">
            <h3 className="text-lg font-medium text-red-600 dark:text-red-400">{title}</h3>
            <p className="text-sm text-gray-600 dark:text-gray-400 mt-2 whitespace-pre-line break-words max-h-[60vh] overflow-y-auto">
              {message}
            </p>
          </div>
        </div>
        <div className="flex justify-end">
          <button
            onClick={onClose}
            className="px-4 py-2 text-sm text-white bg-red-500 hover:bg-red-600 rounded"
          >
            OK
          </button>
        </div>
      </div>
    </div>
  )
}

// A folder to download, and the name of the local folder it goes to.
interface FolderDownload {
  id: string
  name: string
  localName: string
}

// Folders of one selection with the same name, as the platform allows two jobs
// to have, would download into one local folder. Each gets its ID added, and
// again while that is another one's name. Case is ignored on every system, since
// Windows and macOS do, so a selection gives the same folders everywhere.
function withLocalNames(folders: wailsapp.FileItemDTO[]): FolderDownload[] {
  const count = new Map<string, number>()
  for (const { name } of folders) {
    const key = name.toLowerCase()
    count.set(key, (count.get(key) ?? 0) + 1)
  }
  const taken = new Set(count.keys())
  return folders.map(({ id, name }) => {
    let localName = name
    if (count.get(name.toLowerCase())! > 1) {
      do {
        localName += `_${id}`
      } while (taken.has(localName.toLowerCase()))
      taken.add(localName.toLowerCase())
    }
    return { id, name, localName }
  })
}

// How StartFolderUpload begins its answer when the folder to upload into is the problem
const DESTINATION_REFUSED = 'Destination folder not found or inaccessible'

// How many items a dialog names before it counts the others
const MAX_NAMES = 20

export function FileBrowserTab() {
  const {
    local,
    remote,
    getLocalSelectedItems,
    getRemoteSelectedItems,
    clearLocalSelection,
    clearRemoteSelection,
    refreshLocal,
    refreshRemote,
    deleteRemoteItems,
    recoverTrashItems,
    purgeTrashItems,
  } = useFileBrowserStore()

  const isTrashMode = remote.mode === 'trash'

  // Tab navigation for switching to Transfers after starting transfers
  const { switchToTab } = useTabNavigation()

  // Resizable pane state
  const [leftPaneWidth, setLeftPaneWidth] = useState(50) // Percentage
  const [isResizing, setIsResizing] = useState(false)

  // Transfer state
  const [isUploading, setIsUploading] = useState(false)
  const [isDownloading, setIsDownloading] = useState(false)
  const [isDeleting, setIsDeleting] = useState(false)

  // Confirmation dialogs with optional warning.
  // Frozen fields snapshot state at click time so confirm uses the original destination.
  const [uploadConfirm, setUploadConfirm] = useState<{
    items: wailsapp.FileItemDTO[]
    destPath: string                  // Names frozenDestFolderId — the two are snapshotted together
    folderCount: number
    frozenDestFolderId: string        // Snapshot at click time to avoid stale navigation
  } | null>(null)
  const [downloadConfirm, setDownloadConfirm] = useState<{
    items: wailsapp.FileItemDTO[]
    destPath: string
    folderCount: number
    frozenLocalPath: string           // Snapshot at click time to avoid stale navigation
  } | null>(null)
  const [deleteConfirm, setDeleteConfirm] = useState<wailsapp.FileItemDTO[] | null>(null)
  const [recoverConfirm, setRecoverConfirm] = useState<wailsapp.FileItemDTO[] | null>(null)
  const [purgeConfirm, setPurgeConfirm] = useState<wailsapp.FileItemDTO[] | null>(null)

  const [errorDialog, setErrorDialog] = useState<{ title: string; message: string } | null>(null)
  const [folderConflict, setFolderConflict] = useState<{
    conflictingFolders: string[]  // Local names of the folders that already exist
    allFolders: FolderDownload[]
    files: wailsapp.FileItemDTO[]
    destLocalPath: string
  } | null>(null)

  const [mergeConfirm, setMergeConfirm] = useState<{
    existingFolders: string[]
    uploadData: {
      files: wailsapp.FileItemDTO[]
      folders: wailsapp.FileItemDTO[]
      destFolderId: string
      tags: string[]
    }
  } | null>(null)

  const [uploadTagsInput, setUploadTagsInput] = useState('')

  // Status message
  const [status, setStatus] = useState('Select files, then use Upload/Download')

  // Get selection counts
  const localSelectedCount = local.selection.selectedIds.size
  const remoteSelectedCount = remote.selection.selectedIds.size

  // Where an upload would go, and whether that is settled enough to offer it.
  // Covers the modes that forbid uploads outright (Jobs, Trash) as well as the
  // navigation windows in which no destination is resolved yet.
  const uploadDest = useMemo(() => selectRemoteDestination(remote), [remote])

  // Upload availability and reason. The destination is checked ahead of the
  // selection so the button says why uploading is unavailable even before the
  // user has picked anything.
  const uploadState = useMemo(() => {
    if (!uploadDest.ready) {
      return { allowed: false, reason: uploadDest.reason }
    }
    if (localSelectedCount === 0) {
      return { allowed: false, reason: 'Select files' }
    }
    return { allowed: true, reason: '' }
  }, [uploadDest, localSelectedCount])

  // Handle resize
  const handleMouseDown = useCallback((e: React.MouseEvent) => {
    e.preventDefault()
    setIsResizing(true)

    const handleMouseMove = (e: MouseEvent) => {
      const container = document.getElementById('file-browser-container')
      if (!container) return
      const rect = container.getBoundingClientRect()
      const newWidth = ((e.clientX - rect.left) / rect.width) * 100
      setLeftPaneWidth(Math.max(20, Math.min(80, newWidth)))
    }

    const handleMouseUp = () => {
      setIsResizing(false)
      document.removeEventListener('mousemove', handleMouseMove)
      document.removeEventListener('mouseup', handleMouseUp)
    }

    document.addEventListener('mousemove', handleMouseMove)
    document.addEventListener('mouseup', handleMouseUp)
  }, [])

  // Handle upload button click
  const handleUpload = useCallback(() => {
    if (!uploadState.allowed) return

    const selectedItems = getLocalSelectedItems()
    if (selectedItems.length === 0) return

    // Count folders for confirmation dialog
    const folderCount = selectedItems.filter(item => item.isFolder).length

    // Snapshot the destination at click time so later navigation cannot move
    // it, and take the label from the same snapshot so the dialog names the
    // folder that will actually receive the files.
    setUploadConfirm({
      items: selectedItems,
      destPath: uploadDest.destLabel,
      folderCount,
      frozenDestFolderId: uploadDest.destFolderId,
    })
  }, [uploadState.allowed, getLocalSelectedItems, uploadDest])

  // Shows why an upload did not start. The dialog belongs to this tab, which a
  // folder upload leaves for Transfers, and the row it showed there while
  // checking the destination has nothing left to turn into.
  const showUploadError = useCallback((title: string, message: string) => {
    useTransferStore.getState().setFolderCheckStatus(null)
    switchToTab('File Browser')
    setErrorDialog({ title, message })
  }, [switchToTab])

  const proceedWithUpload = useCallback(async (
    files: wailsapp.FileItemDTO[],
    folders: wailsapp.FileItemDTO[],
    destFolderId: string,
    tags: string[]
  ) => {
    setIsUploading(true)
    const totalItems = files.length + folders.length
    setStatus(`Uploading ${totalItems} item(s)...`)

    try {
      // Validate destination folder before any transfers — it may have been deleted during confirmation
      try {
        await App.ValidateRemoteFolder(destFolderId)
      } catch {
        showUploadError('Invalid Destination',
          'The destination folder is no longer accessible. Please select a new destination and try again.')
        setStatus('')
        setIsUploading(false)
        return
      }

      // Switch to Transfers tab early for folder uploads
      if (folders.length > 0) {
        switchToTab('Transfers')
      }

      // Upload folders first using StartFolderUpload. It returns before it has
      // looked for files, so there is no file count to report here. A refused
      // folder does not hold back the rest, unless it is the destination that
      // is refused, which every folder and file goes to.
      const mergedInto: string[] = []
      const refused: string[] = []
      let foldersStarted = 0
      let filesToStart = files
      for (const folder of folders) {
        setStatus(`Uploading folder: ${folder.name}...`)
        console.log(`[FileBrowserTab] Starting folder upload: ${folder.name} (id: ${folder.id}) to ${destFolderId}`)
        const result = await App.StartFolderUpload(folder.id, destFolderId, tags)
        console.log(`[FileBrowserTab] Folder upload result:`, result)
        if (result.error) {
          console.error(`Folder upload error for ${folder.name}:`, result.error)
          if (result.error.startsWith(DESTINATION_REFUSED)) {
            const rest = [...folders.slice(folders.indexOf(folder)), ...files].map(item => item.name)
            const more = rest.length > MAX_NAMES ? ` and ${rest.length - MAX_NAMES} more` : ''
            refused.push(result.error, `Not uploaded: ${rest.slice(0, MAX_NAMES).join(', ')}${more}.`,
              'Select another destination and upload them there.')
            filesToStart = []
            break
          }
          refused.push(`${folder.name}: ${result.error}`)
          continue
        }
        foldersStarted++
        if (result.mergedInto) {
          console.log(`[FileBrowserTab] Merged into existing folder: ${result.mergedInto}`)
          mergedInto.push(result.mergedInto)
        } else {
          console.log(`[FileBrowserTab] Folder upload success: ${result.foldersCreated} folders, ${result.filesQueued} files queued`)
        }
      }

      if (refused.length > 0) {
        showUploadError('Folder Upload Failed', refused.join('\n\n'))
      }

      // Upload individual files using transfer queue.
      // Batch grouping for 50+ files to collapse into single row in Transfers tab.
      if (filesToStart.length > 0) {
        const batchID = files.length >= 50 ? `fb_upload_${Date.now()}` : undefined
        const batchLabel = files.length >= 50 ? `Upload: ${files.length} files` : undefined
        const requests = filesToStart.map(item => ({
          type: 'upload',
          source: item.id,
          dest: destFolderId,
          name: item.name,
          size: item.size ?? 0,
          sourceLabel: 'FileBrowser',
          tags: tags.length > 0 ? tags : undefined,
          batchID,
          batchLabel,
        }))
        await App.StartTransfers(requests)
      }

      const count = (folderCount: number, fileCount: number) =>
        [folderCount > 0 && `${folderCount} folder(s)`, fileCount > 0 && `${fileCount} file(s)`].filter(Boolean).join(' and ')
      const started = count(foldersStarted, filesToStart.length)
      const notStarted = count(folders.length - foldersStarted, files.length - filesToStart.length)
      const statusParts = []
      if (started) statusParts.push(`Upload started: ${started}.`)
      if (mergedInto.length > 0) statusParts.push(`Merging into existing folder(s): ${mergedInto.join(', ')}.`)
      if (notStarted) statusParts.push(`Not uploaded: ${notStarted}.`)
      // What was refused altogether stays selected, for another try.
      if (started) clearLocalSelection()
      setStatus(statusParts.join(' '))

      if (refused.length === 0) {
        switchToTab('Transfers')
      }

      setTimeout(() => refreshRemote(), 2000)
    } catch (error) {
      console.error('Upload failed:', error)
      setStatus(`Upload failed: ${error instanceof Error ? error.message : String(error)}`)
    } finally {
      setIsUploading(false)
    }
  }, [clearLocalSelection, switchToTab, refreshRemote, showUploadError])

  const parsedUploadTags = useMemo(() => {
    if (!uploadTagsInput.trim()) return []
    return uploadTagsInput.split(',').map(t => t.trim()).filter(Boolean)
  }, [uploadTagsInput])

  // Confirm upload — checks for existing folders to offer merge before proceeding
  const confirmUpload = useCallback(async () => {
    if (!uploadConfirm) return

    const tags = parsedUploadTags
    setUploadConfirm(null)
    setUploadTagsInput('')

    // Separate files and folders
    const files = uploadConfirm.items.filter(item => !item.isFolder)
    const folders = uploadConfirm.items.filter(item => item.isFolder)

    // Use the frozen destination from click time instead of live store state
    const destFolderId = uploadConfirm.frozenDestFolderId

    // Check if any folders already exist before uploading.
    // Uses batch check with shared cache (single API paginate instead of N calls).
    //
    // Tab.Panel is configured with unmount={false} (App.tsx) so component state
    // survives tab navigation. If the user navigates to another tab during the
    // preflight check and a modal needs to open (merge prompt or error dialog),
    // we explicitly snap back to File Browser first — otherwise the modal would
    // render inside a hidden panel and never reach the user.
    if (folders.length > 0) {
      const displayName = folders.length === 1
        ? folders[0].name
        : `${folders.length} folders`
      // Switch to Transfers immediately so the user sees their action is being
      // worked on. The destination check can take many seconds; the progress
      // counter lives on the Transfers tab via folderCheckStatus. If the check
      // later needs a modal (merge/error), the handlers below snap back to
      // File Browser so the dialog renders in an active panel.
      switchToTab('Transfers')
      const startMs = Date.now()
      const updateCheckStatus = () => {
        const elapsed = Math.floor((Date.now() - startMs) / 1000)
        const msg = `Checking destination — ${elapsed}s… (this may take some time)`
        setStatus(msg)
        useTransferStore.getState().setFolderCheckStatus({ folderName: displayName, message: msg })
      }
      updateCheckStatus() // immediate first tick at 0s
      const intervalID = window.setInterval(updateCheckStatus, 1000)

      let existingFolders: string[] = []
      try {
        const folderNames = folders.map(f => f.name)
        const checks = await App.CheckFoldersExistForUpload(folderNames, destFolderId)

        const dtoError = checks.find(c => c?.error)
        if (dtoError) {
          showUploadError('Upload Error', `Failed to check for existing folders: ${dtoError.error}`)
          setStatus('')
          return
        }

        existingFolders = folderNames.filter((_, i) => checks[i]?.exists)
      } catch (err) {
        showUploadError('Upload Error',
          `Failed to check for existing folders: ${err instanceof Error ? err.message : String(err)}`)
        setStatus('')
        return
      } finally {
        clearInterval(intervalID)
      }

      // If any folders exist, show merge confirmation dialog
      if (existingFolders.length > 0) {
        useTransferStore.getState().setFolderCheckStatus(null)
        switchToTab('File Browser')
        setMergeConfirm({
          existingFolders,
          uploadData: { files, folders, destFolderId, tags }
        })
        setStatus('Waiting for merge confirmation…')
        return
      }

      // NOTE: Do NOT clear folderCheckStatus here yet. StartFolderUpload() still does
      // warmup, validation, and pre-registration work before emitting visible events.
      // The transferStore auto-clears it when the first visible replacement appears
      // (creating_folders enumeration or batch pre-registration).
    }

    // No existing folders - proceed directly
    await proceedWithUpload(files, folders, destFolderId, tags)
  }, [uploadConfirm, parsedUploadTags, proceedWithUpload, showUploadError, switchToTab])

  const confirmMerge = useCallback(async () => {
    if (!mergeConfirm) return
    const { files, folders, destFolderId, tags } = mergeConfirm.uploadData
    setMergeConfirm(null)
    await proceedWithUpload(files, folders, destFolderId, tags)
  }, [mergeConfirm, proceedWithUpload])

  const cancelMerge = useCallback(() => {
    setMergeConfirm(null)
    setStatus('Upload cancelled.')
  }, [])

  // Handle download button click
  const handleDownload = useCallback(() => {
    if (remoteSelectedCount === 0) return

    const selectedItems = getRemoteSelectedItems()
    if (selectedItems.length === 0) return

    const folderCount = selectedItems.filter(item => item.isFolder).length

    const destPath = local.currentPath || 'Home'

    // Snapshot local path at click time to prevent stale references
    setDownloadConfirm({
      items: selectedItems,
      destPath,
      folderCount,
      frozenLocalPath: local.currentPath,
    })
  }, [remoteSelectedCount, getRemoteSelectedItems, local.currentPath])

  // Confirm download
  const confirmDownload = useCallback(async () => {
    if (!downloadConfirm) return

    // Use frozen local path from click time instead of live store state
    const destLocalPath = downloadConfirm.frozenLocalPath

    setDownloadConfirm(null)
    setIsDownloading(true)

    const files = downloadConfirm.items.filter(item => !item.isFolder)
    const folders = withLocalNames(downloadConfirm.items.filter(item => item.isFolder))

    const totalItems = files.length + folders.length
    setStatus(`Downloading ${totalItems} item(s)...`)

    try {
      // Validate local destination before starting — it may have been removed during confirmation
      try {
        await App.ValidateLocalDirectory(destLocalPath)
      } catch {
        setErrorDialog({
          title: 'Invalid Destination',
          message: `The local destination "${destLocalPath}" is no longer accessible.`
        })
        setIsDownloading(false)
        return
      }

      // Check for folder conflicts before downloading
      if (folders.length > 0) {
        const conflicting: string[] = []
        for (const folder of folders) {
          const check = await App.CheckLocalFolderExists(folder.localName, destLocalPath)
          if (check.exists) {
            conflicting.push(folder.localName)
          }
        }

        if (conflicting.length > 0) {
          // Show conflict dialog — download will resume from the chosen handler
          setFolderConflict({
            conflictingFolders: conflicting,
            allFolders: folders,
            files,
            destLocalPath,
          })
          setIsDownloading(false)
          return
        }
      }

      await startFolderDownloads(folders, files, destLocalPath)
    } catch (error) {
      console.error('Download failed:', error)
      setStatus(`Download failed: ${error instanceof Error ? error.message : String(error)}`)
    } finally {
      setIsDownloading(false)
    }
  }, [downloadConfirm])

  // Extracted so both confirmDownload and conflict dialog handlers can call it.
  // overwrite names the local folders the user was told will be deleted. The
  // others are merged into, should one have appeared since.
  const startFolderDownloads = useCallback(async (
    folders: FolderDownload[],
    files: wailsapp.FileItemDTO[],
    destLocalPath: string,
    overwrite: string[] = [],
  ) => {
    setIsDownloading(true)
    try {
      // Switch to Transfers tab early so users can see scanning progress
      if (folders.length > 0) {
        switchToTab('Transfers')
      }

      // Download folders using recursive folder download. A refused folder does
      // not hold back the rest.
      const refused: string[] = []
      const withID: string[] = []
      for (const { id, name, localName } of folders) {
        setStatus(`Scanning folder: ${localName}...`)
        const result = await App.StartFolderDownload(
          id, localName, destLocalPath, overwrite.includes(localName) ? 'overwrite' : 'merge')
        if (result.error) {
          console.error(`Folder download error for ${localName}:`, result.error)
          refused.push(`${localName}: ${result.error}`)
        } else {
          setStatus(`Downloading folder: ${localName}...`)
          if (localName !== name) withID.push(localName)
        }
      }
      if (refused.length > 0) {
        // The dialog belongs to this tab, so it is seen only from here.
        switchToTab('File Browser')
        setErrorDialog({ title: 'Folder Download Failed', message: refused.join('\n\n') })
      }

      // Download individual files using transfer queue
      if (files.length > 0) {
        const batchID = files.length >= 50 ? `fb_download_${Date.now()}` : undefined
        const batchLabel = files.length >= 50 ? `Download: ${files.length} files` : undefined
        const requests = files.map(item => ({
          type: 'download',
          source: item.id,
          dest: destLocalPath.endsWith('/')
            ? destLocalPath + item.name
            : destLocalPath + '/' + item.name,
          name: item.name,
          size: item.size ?? 0,
          sourceLabel: 'FileBrowser',
          batchID,
          batchLabel,
        }))
        await App.StartTransfers(requests)
      }

      clearRemoteSelection()

      const startedParts = []
      if (folders.length > refused.length) startedParts.push(`${folders.length - refused.length} folder(s)`)
      if (files.length > 0) startedParts.push(`${files.length} file(s)`)
      const statusParts = []
      if (startedParts.length > 0) statusParts.push(`Download started: ${startedParts.join(' and ')}.`)
      if (withID.length > 0) statusParts.push(`Folder IDs were added to folders with the same name: ${withID.join(', ')}.`)
      if (refused.length > 0) statusParts.push(`Not downloaded: ${refused.length} folder(s).`)
      setStatus(statusParts.join(' '))

      if (refused.length === 0) {
        switchToTab('Transfers')
      }

      setTimeout(() => { refreshLocal() }, 2000)
    } catch (error) {
      console.error('Download failed:', error)
      setStatus(`Download failed: ${error instanceof Error ? error.message : String(error)}`)
    } finally {
      setIsDownloading(false)
    }
  }, [clearRemoteSelection, refreshLocal, switchToTab])

  // Conflict dialog handlers
  const handleConflictMerge = useCallback(() => {
    if (!folderConflict) return
    const { allFolders, files, destLocalPath } = folderConflict
    setFolderConflict(null)
    startFolderDownloads(allFolders, files, destLocalPath)
  }, [folderConflict, startFolderDownloads])

  const handleConflictOverwrite = useCallback(() => {
    if (!folderConflict) return
    const { conflictingFolders, allFolders, files, destLocalPath } = folderConflict
    setFolderConflict(null)
    startFolderDownloads(allFolders, files, destLocalPath, conflictingFolders)
  }, [folderConflict, startFolderDownloads])

  const handleConflictSkip = useCallback(() => {
    if (!folderConflict) return
    const { conflictingFolders, allFolders, files, destLocalPath } = folderConflict
    setFolderConflict(null)
    // Skip conflicting folders, download non-conflicting ones
    const nonConflicting = allFolders.filter(f => !conflictingFolders.includes(f.localName))
    if (nonConflicting.length > 0 || files.length > 0) {
      startFolderDownloads(nonConflicting, files, destLocalPath)
    } else {
      setStatus('All folders skipped — nothing to download.')
    }
  }, [folderConflict, startFolderDownloads])

  const handleConflictCancel = useCallback(() => {
    setFolderConflict(null)
    setStatus('Download cancelled.')
  }, [])

  // Handle delete button click
  const handleDelete = useCallback(() => {
    if (remoteSelectedCount === 0) return

    const selectedItems = getRemoteSelectedItems()
    if (selectedItems.length === 0) return

    setDeleteConfirm(selectedItems)
  }, [remoteSelectedCount, getRemoteSelectedItems])

  // Confirm delete
  const confirmDelete = useCallback(async () => {
    if (!deleteConfirm) return

    setDeleteConfirm(null)
    setIsDeleting(true)
    setStatus(`Moving ${deleteConfirm.length} item(s) to Trash...`)

    try {
      const result = await deleteRemoteItems(deleteConfirm)

      if (result.failed > 0) {
        setStatus(`Moved ${result.deleted} item(s) to Trash, ${result.failed} failed`)
      } else {
        setStatus(`Moved ${result.deleted} item(s) to Trash`)
      }
    } catch (error) {
      console.error('Move to Trash failed:', error)
      setStatus(`Move to Trash failed: ${error instanceof Error ? error.message : String(error)}`)
    } finally {
      setIsDeleting(false)
    }
  }, [deleteConfirm, deleteRemoteItems])

  // Trash: recover / purge handlers
  const handleRecover = useCallback(() => {
    const selected = getRemoteSelectedItems()
    if (selected.length === 0) return
    setRecoverConfirm(selected)
  }, [getRemoteSelectedItems])

  const handlePurge = useCallback(() => {
    const selected = getRemoteSelectedItems()
    if (selected.length === 0) return
    setPurgeConfirm(selected)
  }, [getRemoteSelectedItems])

  const confirmRecover = useCallback(async () => {
    if (!recoverConfirm) return
    const items = recoverConfirm
    setRecoverConfirm(null)
    setStatus(`Recovering ${items.length} item(s)...`)
    const result = await recoverTrashItems(items)
    if (result.error) {
      setErrorDialog({ title: 'Recover Failed', message: result.error })
      setStatus('Recover failed')
    } else {
      setStatus(`Recovered ${result.recovered} item(s) to their original location`)
    }
  }, [recoverConfirm, recoverTrashItems])

  const confirmPurge = useCallback(async () => {
    if (!purgeConfirm) return
    const items = purgeConfirm
    setPurgeConfirm(null)
    setStatus(`Permanently deleting ${items.length} item(s)...`)
    const result = await purgeTrashItems(items)
    if (result.error) {
      setErrorDialog({ title: 'Delete Failed', message: result.error })
      setStatus('Permanent delete failed')
    } else {
      setStatus(`Permanently deleted ${result.deleted} item(s)`)
    }
  }, [purgeConfirm, purgeTrashItems])

  // Upload button text
  const uploadButtonText = useMemo(() => {
    if (!uploadState.allowed && uploadState.reason) {
      return uploadState.reason
    }
    if (localSelectedCount > 0) {
      return `Upload ${localSelectedCount}`
    }
    return 'Upload'
  }, [uploadState, localSelectedCount])

  return (
    <div className="flex flex-col h-full">
      {/* Status bar (above the panes; only shown when there's a message) */}
      {status && (
        <div className="px-3 py-1 text-sm text-gray-600 dark:text-gray-400 border-b border-gray-200 dark:border-gray-700 bg-gray-50 dark:bg-gray-800">
          {status}
        </div>
      )}

      {/* Two-pane layout */}
      <div
        id="file-browser-container"
        className="flex-1 flex overflow-hidden"
        style={{ cursor: isResizing ? 'col-resize' : undefined }}
      >
        {/* Left pane - Local browser */}
        <div
          className="flex flex-col overflow-hidden border-r border-gray-200 dark:border-gray-700"
          style={{ width: `${leftPaneWidth}%` }}
        >
          {/* Header */}
          <div className="flex items-center justify-between px-3 py-2 bg-gray-100 dark:bg-gray-800 border-b border-gray-200 dark:border-gray-700">
            <span className="font-bold text-sm">Local Files</span>
            <button
              onClick={handleUpload}
              disabled={!uploadState.allowed || isUploading}
              title={uploadState.reason || 'Upload selected files to Rescale'}
              className={`flex items-center gap-1 px-3 py-1 text-sm rounded ${
                uploadState.allowed && !isUploading
                  ? 'bg-blue-500 text-white hover:bg-blue-600'
                  : 'bg-gray-300 dark:bg-gray-600 text-gray-500 dark:text-gray-400 cursor-not-allowed'
              }`}
            >
              <ArrowUpTrayIcon className="w-4 h-4" />
              {uploadButtonText}
              {uploadState.allowed && <span className="text-xs">&rarr;</span>}
            </button>
          </div>

          {/* Local browser */}
          <div className="flex-1 overflow-hidden">
            <LocalBrowser />
          </div>
        </div>

        {/* Resize handle */}
        <div
          className="w-1 bg-gray-200 dark:bg-gray-700 hover:bg-blue-400 cursor-col-resize flex-shrink-0"
          onMouseDown={handleMouseDown}
        />

        {/* Right pane - Remote browser */}
        <div
          className="flex flex-col overflow-hidden"
          style={{ width: `${100 - leftPaneWidth}%` }}
        >
          {/* Header */}
          <div className="flex items-center justify-between gap-2 px-3 py-2 bg-gray-100 dark:bg-gray-800 border-b border-gray-200 dark:border-gray-700 min-w-0">
            <span className="font-bold text-sm flex-shrink-0">Rescale Files</span>
            <div className="flex items-center justify-end gap-2 min-w-0">
              {isTrashMode ? (
                <>
                  <button
                    onClick={handleRecover}
                    disabled={remoteSelectedCount === 0}
                    title="Recover selected items to their original location"
                    className={`flex items-center gap-1 px-3 py-1 text-sm rounded min-w-0 max-w-[10rem] ${
                      remoteSelectedCount > 0
                        ? 'bg-blue-500 text-white hover:bg-blue-600'
                        : 'bg-gray-300 dark:bg-gray-600 text-gray-500 dark:text-gray-400 cursor-not-allowed'
                    }`}
                  >
                    <ArrowUturnLeftIcon className="w-4 h-4 flex-shrink-0" />
                    <span className="truncate">Recover</span>
                  </button>
                  <button
                    onClick={handlePurge}
                    disabled={remoteSelectedCount === 0}
                    title="Permanently delete selected items - cannot be undone"
                    className={`flex items-center gap-1 px-3 py-1 text-sm rounded min-w-0 max-w-[12rem] ${
                      remoteSelectedCount > 0
                        ? 'bg-red-500 text-white hover:bg-red-600'
                        : 'bg-gray-300 dark:bg-gray-600 text-gray-500 dark:text-gray-400 cursor-not-allowed'
                    }`}
                  >
                    <TrashIcon className="w-4 h-4 flex-shrink-0" />
                    <span className="truncate">Delete Permanently</span>
                  </button>
                </>
              ) : (
                <>
                  <button
                    onClick={handleDownload}
                    disabled={remoteSelectedCount === 0 || isDownloading}
                    title="Download selected files to local"
                    className={`flex items-center gap-1 px-3 py-1 text-sm rounded min-w-0 max-w-[11rem] ${
                      remoteSelectedCount > 0 && !isDownloading
                        ? 'bg-blue-500 text-white hover:bg-blue-600'
                        : 'bg-gray-300 dark:bg-gray-600 text-gray-500 dark:text-gray-400 cursor-not-allowed'
                    }`}
                  >
                    <span className="text-xs flex-shrink-0">&larr;</span>
                    <ArrowDownTrayIcon className="w-4 h-4 flex-shrink-0" />
                    <span className="truncate">
                      {remoteSelectedCount > 0 ? `Download ${remoteSelectedCount}` : 'Download'}
                    </span>
                  </button>
                  <button
                    onClick={handleDelete}
                    disabled={remoteSelectedCount === 0 || isDeleting}
                    title="Move selected items to Trash (recoverable)"
                    className={`flex items-center gap-1 px-3 py-1 text-sm rounded min-w-0 max-w-[8rem] ${
                      remoteSelectedCount > 0 && !isDeleting
                        ? 'bg-red-500 text-white hover:bg-red-600'
                        : 'bg-gray-300 dark:bg-gray-600 text-gray-500 dark:text-gray-400 cursor-not-allowed'
                    }`}
                  >
                    <TrashIcon className="w-4 h-4 flex-shrink-0" />
                    <span className="truncate">Delete</span>
                  </button>
                </>
              )}
            </div>
          </div>

          {/* Remote browser */}
          <div className="flex-1 overflow-hidden">
            <RemoteBrowser />
          </div>
        </div>
      </div>

      {/* Confirmation dialogs */}
      <ConfirmDialog
        isOpen={uploadConfirm !== null}
        title="Confirm Upload"
        message={`Upload ${uploadConfirm?.items.length ?? 0} item(s) to:\n${uploadConfirm?.destPath ?? ''}`}
        confirmText="Upload"
        warning={
          uploadConfirm && uploadConfirm.folderCount > 0
            ? `${uploadConfirm.folderCount} folder(s) will be uploaded recursively (merge mode: reuse existing folders).`
            : undefined
        }
        onConfirm={confirmUpload}
        onCancel={() => { setUploadConfirm(null); setUploadTagsInput('') }}
      >
        <div className="mb-4">
          <label className="block text-xs font-medium text-gray-500 mb-1">Tags (optional, comma-separated)</label>
          <input
            type="text"
            value={uploadTagsInput}
            onChange={(e) => setUploadTagsInput(e.target.value)}
            placeholder="e.g. simulation, cfd, v2"
            className="w-full px-3 py-1.5 text-sm border border-gray-300 dark:border-gray-600 rounded bg-white dark:bg-gray-800 focus:outline-none focus:ring-1 focus:ring-blue-500"
          />
          {parsedUploadTags.length > 0 && (
            <div className="flex flex-wrap gap-1 mt-1.5">
              {parsedUploadTags.map((tag, i) => (
                <span key={i} className="text-xs px-1.5 py-0.5 rounded bg-blue-100 text-blue-700 dark:bg-blue-900/30 dark:text-blue-400">
                  {tag}
                </span>
              ))}
            </div>
          )}
        </div>
      </ConfirmDialog>

      <ConfirmDialog
        isOpen={downloadConfirm !== null}
        title="Confirm Download"
        message={`Download ${downloadConfirm?.items.length ?? 0} item(s) to:\n${downloadConfirm?.destPath ?? ''}`}
        confirmText="Download"
        warning={
          downloadConfirm && downloadConfirm.folderCount > 0
            ? `${downloadConfirm.folderCount} folder(s) will be downloaded recursively.`
            : undefined
        }
        onConfirm={confirmDownload}
        onCancel={() => setDownloadConfirm(null)}
      />

      <ConfirmDialog
        isOpen={deleteConfirm !== null}
        title="Move to Trash"
        message={`Move ${deleteConfirm?.length ?? 0} item(s) to Trash?\n\nYou can recover them from the Trash view.`}
        confirmText="Move to Trash"
        onConfirm={confirmDelete}
        onCancel={() => setDeleteConfirm(null)}
      />

      <ConfirmDialog
        isOpen={recoverConfirm !== null}
        title="Recover from Trash"
        message={`Recover ${recoverConfirm?.length ?? 0} item(s) to their original location?`}
        confirmText="Recover"
        onConfirm={confirmRecover}
        onCancel={() => setRecoverConfirm(null)}
      />

      <ConfirmDialog
        isOpen={purgeConfirm !== null}
        title="Delete Permanently"
        message={`Permanently delete ${purgeConfirm?.length ?? 0} item(s) from your trash?`}
        confirmText="Delete Permanently"
        isDanger
        warning="This action is permanent and cannot be undone."
        onConfirm={confirmPurge}
        onCancel={() => setPurgeConfirm(null)}
      />

      <ConfirmDialog
        isOpen={mergeConfirm !== null}
        title="Folder Already Exists"
        message={
          mergeConfirm
            ? `The following folder${mergeConfirm.existingFolders.length > 1 ? 's' : ''} already exist${mergeConfirm.existingFolders.length === 1 ? 's' : ''} on Rescale:\n\n${mergeConfirm.existingFolders.map(f => `• ${f}`).join('\n')}\n\nMerge files into the existing folder${mergeConfirm.existingFolders.length > 1 ? 's' : ''}?`
            : ''
        }
        confirmText="Merge"
        warning="A file whose name is already in the folder is uploaded as a second file of that name: Rescale keeps both."
        onConfirm={confirmMerge}
        onCancel={cancelMerge}
      />

      {/* Folder download conflict dialog */}
      {folderConflict && (
        <div className="fixed inset-0 bg-black/50 flex items-center justify-center z-50">
          <div className="bg-white dark:bg-gray-800 rounded-lg shadow-lg p-4 w-96 max-w-[90vw]">
            <h3 className="text-lg font-medium mb-2">Folder Already Exists</h3>
            <p className="text-sm text-gray-600 dark:text-gray-400 mb-2">
              {folderConflict.conflictingFolders.length === 1
                ? `The folder "${folderConflict.conflictingFolders[0]}" already exists locally.`
                : `${folderConflict.conflictingFolders.length} folders already exist locally:`}
            </p>
            {folderConflict.conflictingFolders.length > 1 && (
              <ul className="text-sm text-gray-600 dark:text-gray-400 mb-3 ml-4 list-disc">
                {folderConflict.conflictingFolders.map(name => (
                  <li key={name}>{name}</li>
                ))}
              </ul>
            )}
            <p className="text-sm text-gray-600 dark:text-gray-400 mb-1">
              How would you like to proceed?
            </p>
            <p className="text-sm text-red-600 dark:text-red-400 mb-4">
              Overwrite deletes the entire existing local folder(s) first, including any files
              they hold that are not part of this download.
            </p>
            <div className="flex flex-col gap-2">
              <button
                onClick={handleConflictMerge}
                className="w-full px-4 py-2 text-sm text-white bg-blue-500 hover:bg-blue-600 rounded"
              >
                Merge — replace only files whose size differs
              </button>
              <button
                onClick={handleConflictOverwrite}
                className="w-full px-4 py-2 text-sm text-white bg-red-500 hover:bg-red-600 rounded"
              >
                Overwrite — delete the local folder, then re-download
              </button>
              {folderConflict.allFolders.length > folderConflict.conflictingFolders.length && (
                <button
                  onClick={handleConflictSkip}
                  className="w-full px-4 py-2 text-sm text-gray-700 dark:text-gray-300 bg-gray-200 dark:bg-gray-700 hover:bg-gray-300 dark:hover:bg-gray-600 rounded"
                >
                  Skip conflicting — download only new folders
                </button>
              )}
              <button
                onClick={handleConflictCancel}
                className="w-full px-4 py-2 text-sm text-gray-600 dark:text-gray-400 hover:bg-gray-100 dark:hover:bg-gray-700 rounded"
              >
                Cancel
              </button>
            </div>
          </div>
        </div>
      )}

      <ErrorDialog
        isOpen={errorDialog !== null}
        title={errorDialog?.title ?? 'Error'}
        message={errorDialog?.message ?? ''}
        onClose={() => setErrorDialog(null)}
      />
    </div>
  )
}
