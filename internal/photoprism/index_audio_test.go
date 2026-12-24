package photoprism

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/photoprism/photoprism/internal/config"
	"github.com/photoprism/photoprism/internal/entity"
	"github.com/photoprism/photoprism/pkg/fs"
)

// TestIndexStandaloneAudio indexes a PCM recording without a visual sidecar.
func TestIndexStandaloneAudio(t *testing.T) {
	useTestDb(t, "audio")
	cfg := config.NewMinimalTestConfigWithDb("audio", filepath.Join(t.TempDir(), "storage"))
	old := Config()
	SetConfig(cfg)
	t.Cleanup(func() { SetConfig(old); _ = cfg.CloseDb(); old.RegisterDb() })
	// Mono 16-bit PCM, one second at 8 kHz.
	pcm := make([]byte, 44+16000)
	copy(pcm, "RIFF")
	binary.LittleEndian.PutUint32(pcm[4:], uint32(len(pcm)-8))
	copy(pcm[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(pcm[16:], 16)
	binary.LittleEndian.PutUint16(pcm[20:], 1)
	binary.LittleEndian.PutUint16(pcm[22:], 1)
	binary.LittleEndian.PutUint32(pcm[24:], 8000)
	binary.LittleEndian.PutUint32(pcm[28:], 16000)
	binary.LittleEndian.PutUint16(pcm[32:], 2)
	binary.LittleEndian.PutUint16(pcm[34:], 16)
	copy(pcm[36:], "data")
	binary.LittleEndian.PutUint32(pcm[40:], 16000)
	dst := filepath.Join(cfg.OriginalsPath(), "recording.wav")
	require.NoError(t, os.WriteFile(dst, pcm, fs.ModeFile))
	mf, err := NewMediaFile(dst)
	require.NoError(t, err)
	require.True(t, mf.IsAudio())
	require.True(t, mf.IsMedia())
	require.False(t, mf.IsVideo())
	require.NoError(t, mf.CheckType())
	related, err := mf.RelatedFiles(false)
	require.NoError(t, err)
	require.NotNil(t, related.Main)
	ind := NewIndex(cfg, NewConvert(cfg), NewFiles(), NewPhotos())
	opts := IndexOptionsSingle(cfg)
	res := IndexMain(&related, ind, opts)
	require.True(t, res.Success(), "%v", res.Err)
	var file entity.File
	require.NoError(t, cfg.Db().First(&file, "file_uid = ?", res.FileUID).Error)
	require.True(t, file.FilePrimary)
	require.Equal(t, entity.MediaAudio, file.MediaType)
	var photo entity.Photo
	require.NoError(t, cfg.Db().First(&photo, file.PhotoID).Error)
	require.Equal(t, entity.MediaAudio, photo.PhotoType)
	// The visual original remains primary when a capture also has a sound recording.
	require.NoError(t, fs.Copy("testdata/flash.jpg", filepath.Join(cfg.OriginalsPath(), "recording.jpg"), false))
	related, err = mf.RelatedFiles(false)
	require.NoError(t, err)
	require.True(t, related.Main.IsJpeg())
}
