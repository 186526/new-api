package controller

import (
	"io"
	"net/http"
	"testing"

	"github.com/186526/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestBatchIncompleteOutputKeepsReservation(t *testing.T) {
	for _, scenario := range []struct{ name, report string }{
		{"missing", `{"status":"completed","request_counts":{"total":2,"completed":2,"failed":0}}`},
		{"truncated", `{"status":"completed","request_counts":{"total":2,"completed":2,"failed":0},"output_file_id":"output"}`},
		{"wrong total", `{"status":"completed","request_counts":{"total":1,"completed":1,"failed":0},"output_file_id":"output"}`},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			db := newBatchTestDB(t, func(writer http.ResponseWriter, request *http.Request) {
				switch request.URL.Path {
				case "/v1/files/upload/content":
					io.WriteString(writer, batchExampleInput)
				case "/v1/batches":
					io.WriteString(writer, `{"object":"batch","id":"accepted"}`)
				case "/v1/batches/accepted":
					io.WriteString(writer, scenario.report)
				case "/v1/files/output/content":
					io.WriteString(writer, `{"custom_id":"a","response":{"status_code":200,"body":{"model":"unquoted-batch"}}}`)
				default:
					t.Errorf("unexpected path %s", request.URL.Path)
				}
			})
			require.Equal(t, http.StatusOK, runBatchSubmit().Code)
			var operation model.BatchOperation
			require.NoError(t, db.First(&operation).Error)
			require.ErrorIs(t, processBatchOperation(t.Context(), &operation), model.ErrQuotaReviewInvalid)
			require.Equal(t, model.BatchPending, operation.State)
			quota, err := model.GetUserQuota(55, true)
			require.NoError(t, err)
			require.Equal(t, 3000, quota)
			token, err := model.GetTokenById(72)
			require.NoError(t, err)
			require.Equal(t, 3000, token.RemainQuota)
		})
	}
}
