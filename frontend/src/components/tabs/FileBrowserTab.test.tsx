import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { FileBrowserTab } from './FileBrowserTab'
import * as App from '../../../wailsjs/go/wailsapp/App'
import { wailsapp } from '../../../wailsjs/go/models'
import { RemoteBrowserState, useFileBrowserStore, useTransferStore } from '../../stores'

// The tab reads the active tab name from App's navigation context; mock the
// hook so the tab can be mounted on its own.
const { switchToTab } = vi.hoisted(() => ({ switchToTab: vi.fn() }))
vi.mock('../../App', () => ({
  useTabNavigation: () => ({ activeTabName: 'File Browser', switchToTab }),
}))

const fileItem = (id: string, name: string) => ({
  id, name, isFolder: false, size: 12, modTime: '', path: id,
}) as unknown as wailsapp.FileItemDTO

const contents = (folderId: string) => ({
  folderId, folderPath: folderId, items: [], hasMore: false, nextCursor: '', warning: '',
}) as unknown as wailsapp.FolderContentsDTO

const LOCAL_FILE = fileItem('/home/user/a.txt', 'a.txt')

// The remote pane resolves its root folder ids on mount when they are missing,
// and the local pane loads the home directory when it has no path. Both are
// pre-seeded so each test starts from the view it is about to exercise, with
// one file already selected for upload.
function seedStore(remote: Partial<RemoteBrowserState>) {
  useFileBrowserStore.setState(state => ({
    local: {
      ...state.local,
      currentPath: '/home/user',
      items: [LOCAL_FILE],
      isLoading: false,
      error: null,
      warning: null,
      selection: { selectedIds: new Set([LOCAL_FILE.id]), lastSelectedId: LOCAL_FILE.id },
    },
    remote: {
      ...state.remote,
      mode: 'library',
      currentFolderId: '',
      items: [],
      isLoading: false,
      error: null,
      breadcrumb: [],
      myLibraryId: 'lib-folder-123',
      myJobsId: 'jobs-folder-456',
      selection: { selectedIds: new Set(), lastSelectedId: null },
      pageCache: new Map(),
      ...remote,
    },
  }))
}

// The Upload button is the only control in the local pane's header, and its
// label is the assertion target, so it cannot be queried by its own text.
function uploadButton(): HTMLButtonElement {
  const header = screen.getByText('Local Files').parentElement as HTMLElement
  return within(header).getByRole('button') as HTMLButtonElement
}

const IN_JOB_OUTPUT: Partial<RemoteBrowserState> = {
  mode: 'jobs',
  currentFolderId: 'output-folder-9',
  breadcrumb: [
    { id: 'jobs-folder-456', name: 'My Jobs' },
    { id: 'job-1', name: 'job-1' },
    { id: 'output-folder-9', name: 'Output' },
  ],
}

beforeEach(() => {
  vi.clearAllMocks()
})

afterEach(() => {
  cleanup()
})

describe('FileBrowserTab upload gating', () => {
  it('refuses to upload from a job output folder', () => {
    seedStore(IN_JOB_OUTPUT)
    render(<FileBrowserTab />)

    expect(uploadButton()).toBeDisabled()
    expect(uploadButton()).toHaveTextContent('N/A in Jobs view')
  })

  it('stays disabled while the load triggered by a mode switch is in flight', async () => {
    seedStore(IN_JOB_OUTPUT)
    let release: (v: wailsapp.FolderContentsDTO) => void = () => {}
    vi.mocked(App.ListRemoteFolderPage).mockImplementation(
      () => new Promise<wailsapp.FolderContentsDTO>(r => { release = r })
    )

    render(<FileBrowserTab />)
    fireEvent.click(screen.getByRole('button', { name: 'My Library' }))

    await waitFor(() => expect(uploadButton()).toHaveTextContent('Loading folder...'))
    expect(uploadButton()).toBeDisabled()

    await act(async () => { release(contents('lib-folder-123')) })

    await waitFor(() => expect(uploadButton()).toBeEnabled())
    expect(uploadButton()).toHaveTextContent('Upload 1')
  })

  it('stays disabled when the folder load fails', async () => {
    seedStore(IN_JOB_OUTPUT)
    vi.mocked(App.ListRemoteFolderPage).mockRejectedValue(new Error('network unreachable'))

    render(<FileBrowserTab />)
    fireEvent.click(screen.getByRole('button', { name: 'My Library' }))

    await waitFor(() => expect(uploadButton()).toHaveTextContent('Folder unavailable'))
    expect(uploadButton()).toBeDisabled()
  })
})

describe('FileBrowserTab upload destination', () => {
  it('refuses mid-switch, then uploads to the folder the new view resolved', async () => {
    seedStore(IN_JOB_OUTPUT)
    let release: (v: wailsapp.FolderContentsDTO) => void = () => {}
    vi.mocked(App.ListRemoteFolderPage).mockImplementation(
      () => new Promise<wailsapp.FolderContentsDTO>(r => { release = r })
    )

    render(<FileBrowserTab />)
    fireEvent.click(screen.getByRole('button', { name: 'My Library' }))

    // FR-1: the view has left the job's Output folder but nothing has resolved
    // the new destination yet. Uploading here used to open a dialog naming
    // "My Library" and register the transfer against the Output folder, which
    // the API rejects as immutable once every byte has already moved.
    await waitFor(() => expect(uploadButton()).toHaveTextContent('Loading folder...'))
    fireEvent.click(uploadButton())
    expect(screen.queryByText('Confirm Upload')).toBeNull()
    expect(App.StartTransfers).not.toHaveBeenCalled()

    await act(async () => { release(contents('lib-folder-123')) })
    await waitFor(() => expect(uploadButton()).toBeEnabled())

    fireEvent.click(uploadButton())

    // The dialog must name the folder the transfer will actually target.
    await screen.findByText('Upload 1 item(s) to: My Library')

    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Upload' })) })

    await waitFor(() => expect(App.StartTransfers).toHaveBeenCalled())
    expect(App.ValidateRemoteFolder).toHaveBeenCalledWith('lib-folder-123')
    expect(App.StartTransfers).toHaveBeenCalledWith([
      expect.objectContaining({ type: 'upload', source: LOCAL_FILE.id, dest: 'lib-folder-123' }),
    ])
  })

  it('names the browsed subfolder in the dialog and uploads there', async () => {
    seedStore({
      currentFolderId: 'sub-1',
      breadcrumb: [{ id: 'lib-folder-123', name: 'My Library' }, { id: 'sub-1', name: 'Sub' }],
    })

    render(<FileBrowserTab />)
    expect(uploadButton()).toBeEnabled()

    fireEvent.click(uploadButton())
    await screen.findByText('Upload 1 item(s) to: My Library > Sub')

    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Upload' })) })

    await waitFor(() => expect(App.StartTransfers).toHaveBeenCalled())
    expect(App.StartTransfers).toHaveBeenCalledWith([
      expect.objectContaining({ dest: 'sub-1' }),
    ])
  })

  it('uploads from Legacy Files to the library root and says so', async () => {
    seedStore({
      mode: 'legacy',
      currentFolderId: '',
      breadcrumb: [{ id: '', name: 'Legacy Files' }],
    })

    render(<FileBrowserTab />)
    expect(uploadButton()).toBeEnabled()

    fireEvent.click(uploadButton())
    await screen.findByText('Upload 1 item(s) to: My Library')

    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Upload' })) })

    await waitFor(() => expect(App.StartTransfers).toHaveBeenCalled())
    expect(App.StartTransfers).toHaveBeenCalledWith([
      expect.objectContaining({ dest: 'lib-folder-123' }),
    ])
  })
})

describe('FileBrowserTab folder upload', () => {
  // A folder and a file selected for upload to My Library.
  beforeEach(() => {
    seedStore({ currentFolderId: 'lib-folder-123', breadcrumb: [{ id: 'lib-folder-123', name: 'My Library' }] })
    const folder = { ...fileItem('/home/user/runs', 'runs'), isFolder: true }
    useFileBrowserStore.setState(state => ({
      local: { ...state.local, items: [folder, LOCAL_FILE], selection: { selectedIds: new Set([folder.id, LOCAL_FILE.id]), lastSelectedId: null } },
    }))
  })

  // The upload moves to Transfers and leaves a "Checking destination" row there.
  it.each([
    ['the folder is refused', 'Upload Failed: runs', 'FAKE: folder names are the same', () =>
      vi.mocked(App.StartFolderUpload).mockResolvedValueOnce(
        wailsapp.FolderUploadResultDTO.createFrom({ error: 'FAKE: folder names are the same' }))],
    ['the destination is gone', 'Invalid Destination', /no longer accessible/, () =>
      vi.mocked(App.ValidateRemoteFolder).mockRejectedValueOnce(new Error('404'))],
  ] as const)('says so on this tab, and clears its row in Transfers, when %s', async (_, title, message, refuse) => {
    refuse()
    render(<FileBrowserTab />)
    fireEvent.click(uploadButton())
    fireEvent.click(screen.getByRole('button', { name: 'Upload' }))

    expect(await screen.findByText(title)).toBeInTheDocument()
    expect(screen.getByText(message)).toBeInTheDocument()
    expect(switchToTab).toHaveBeenCalledWith('Transfers')
    expect(switchToTab).toHaveBeenLastCalledWith('File Browser')
    expect(useTransferStore.getState().folderCheckStatus).toBeNull()
    expect(screen.queryByText(/^Uploading/)).toBeNull()
    expect(App.StartTransfers).not.toHaveBeenCalled()
  })

  it('names the existing folder it merges into, and no file count', async () => {
    vi.mocked(App.CheckFoldersExistForUpload).mockResolvedValueOnce([wailsapp.FolderExistsCheckDTO.createFrom({ exists: true })])
    vi.mocked(App.StartFolderUpload).mockResolvedValueOnce(
      wailsapp.FolderUploadResultDTO.createFrom({ filesQueued: 0, mergedInto: 'runs' })
    )
    // The files' transfers start last; held here, the line written before them stays up.
    let started: () => void = () => {}
    vi.mocked(App.StartTransfers).mockImplementationOnce(() => new Promise<void>(r => { started = r }))

    render(<FileBrowserTab />)
    fireEvent.click(uploadButton())
    fireEvent.click(screen.getByRole('button', { name: 'Upload' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Merge' }))
    await waitFor(() => expect(App.StartTransfers).toHaveBeenCalled())
    expect(screen.queryByText(/Merged 0 files/)).toBeNull()

    await act(async () => { started() })
    expect(screen.getByText('Upload started: 1 folder(s) and 1 file(s). Merging into existing folder(s): runs.')).toBeInTheDocument()
  })
})

describe('FileBrowserTab folder download', () => {
  const folderItem = (name: string) => ({ ...fileItem(name, name), isFolder: true })
  const refusal = 'Failed to create root folder: a file named runs is in the way in /home/user'
  const refused = wailsapp.FolderDownloadResultDTO.createFrom({ error: refusal })

  // Selects the folders, confirms the download, and waits for its outcome.
  async function downloadFolders(...names: string[]) {
    seedStore({
      currentFolderId: 'lib-folder-123',
      breadcrumb: [{ id: 'lib-folder-123', name: 'My Library' }],
      items: names.map(folderItem),
      selection: { selectedIds: new Set(names), lastSelectedId: null },
    })
    render(<FileBrowserTab />)
    fireEvent.click(screen.getByRole('button', { name: /Download \d/ }))
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Download' })) })
    await waitFor(() => expect(App.StartFolderDownload).toHaveBeenCalledTimes(names.length))
  }

  it('shows a refusal on the tab its dialog is part of, and claims no start', async () => {
    vi.mocked(App.StartFolderDownload).mockResolvedValueOnce(refused)
    await downloadFolders('runs')

    expect(await screen.findByText('Folder Download Failed')).toBeInTheDocument()
    expect(screen.getByText(`runs: ${refusal}`)).toBeInTheDocument()
    expect(switchToTab).toHaveBeenLastCalledWith('File Browser')
    expect(screen.getByText('Not downloaded: 1 folder(s).')).toBeInTheDocument()
    expect(screen.queryByText(/Download started/)).toBeNull()
  })

  it('counts only the folders that started', async () => {
    vi.mocked(App.StartFolderDownload).mockResolvedValueOnce(refused)
    await downloadFolders('runs', 'mesh')

    expect(await screen.findByText('Download started: 1 folder(s). Not downloaded: 1 folder(s).')).toBeInTheDocument()
  })
})

describe('FileBrowserTab remote empty state', () => {
  it('calls an empty folder in My Library a folder, and only the empty top the library', () => {
    const root = { id: 'lib-folder-123', name: 'My Library' }
    seedStore({ currentFolderId: 'sub-1', breadcrumb: [root, { id: 'sub-1', name: 'runs' }] })
    render(<FileBrowserTab />)
    expect(screen.getByText('This folder is empty')).toBeTruthy()
    expect(screen.queryByText('Your library is empty')).toBeNull()
    cleanup()

    seedStore({ currentFolderId: root.id, breadcrumb: [root] })
    render(<FileBrowserTab />)
    expect(screen.getByText('Your library is empty')).toBeTruthy()
  })
})
