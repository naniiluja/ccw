import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { describe, expect, it } from 'vitest'
import { renderApp, useSession as seedSession } from '@/test/render'
import { server } from '@/test/server'

const stored = { model: 'groq/vision-1', noVision: ['llama-a', 'llama-b'] }

function mock() {
  const bodies: { model: string; noVision: string[] }[] = []
  server.use(
    http.get('*/providers', () => HttpResponse.json({ providers: [] })),
    http.get('*/accounts', () => HttpResponse.json({ accounts: [] })),
    http.get('*/api/vision', () => HttpResponse.json(stored)),
    http.post('*/api/vision', async ({ request }) => {
      bodies.push((await request.json()) as { model: string; noVision: string[] })
      return HttpResponse.json(bodies[0])
    }),
  )
  return bodies
}

async function openTab() {
  const user = userEvent.setup()
  seedSession()
  renderApp('/providers')
  await user.click(await screen.findByRole('tab', { name: 'Vision' }))
  return user
}

const save = () => screen.getByRole('button', { name: 'Lưu vision' })

describe('vision tab', () => {
  it('shows the stored config and the fixed limits', async () => {
    mock()
    await openTab()
    expect(await screen.findByLabelText('Model mô tả ảnh')).toHaveValue('groq/vision-1')
    expect(screen.getByLabelText('Model không có vision')).toHaveValue('llama-a\nllama-b')
    expect(screen.getByText(/tối đa 4 ảnh mỗi request, mỗi ảnh tối đa 4 MiB/)).toBeInTheDocument()
  })

  it('sends the edited config', async () => {
    const bodies = mock()
    const user = await openTab()
    const ids = await screen.findByLabelText('Model không có vision')
    await user.clear(ids)
    await user.type(ids, 'only-one')
    await user.click(save())
    await waitFor(() => expect(bodies).toHaveLength(1))
    expect(bodies[0]).toEqual({ model: 'groq/vision-1', noVision: ['only-one'] })
  })

  it('clears the describing model', async () => {
    const bodies = mock()
    const user = await openTab()
    await user.clear(await screen.findByLabelText('Model mô tả ảnh'))
    await user.click(save())
    await waitFor(() => expect(bodies).toHaveLength(1))
    expect(bodies[0].model).toBe('')
  })

  it('refuses a describing model that is not provider/model', async () => {
    const bodies = mock()
    const user = await openTab()
    const m = await screen.findByLabelText('Model mô tả ảnh')
    await user.clear(m)
    await user.type(m, 'bad')
    await user.click(save())
    expect(await screen.findByText('Nhập dạng nhà-cung-cấp/model')).toBeInTheDocument()
    expect(bodies).toHaveLength(0)
  })

  it('shows a Vietnamese message when the server refuses', async () => {
    mock()
    server.use(
      http.post('*/api/vision', () =>
        HttpResponse.json({ error: 'model not found' }, { status: 400 }),
      ),
    )
    const user = await openTab()
    await screen.findByLabelText('Model mô tả ảnh')
    await user.click(save())
    expect(
      await screen.findByText('Máy chủ từ chối cấu hình vision. Kiểm tra lại model.'),
    ).toBeInTheDocument()
    expect(screen.queryByText(/not found/)).not.toBeInTheDocument()
  })
})
