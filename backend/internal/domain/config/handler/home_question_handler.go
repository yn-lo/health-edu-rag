package handler

import (
	"net/http"
	"net/url"
	"strconv"

	"health-edu-rag/internal/domain/config/service"
	apperrors "health-edu-rag/internal/shared/errors"
	"health-edu-rag/internal/shared/response"
)

// 省略 department_id 表示全院。显式空值、重复参数和非正数不能被当作全院。
func questionDepartment(r *http.Request) (*int64, error) {
	if r.URL.RawQuery == "" {
		return nil, nil
	}
	q, parseErr := url.ParseQuery(r.URL.RawQuery)
	id, err := strconv.ParseInt(q.Get("department_id"), 10, 64)
	if parseErr != nil || err != nil || len(q) != 1 || len(q["department_id"]) != 1 || id <= 0 {
		return nil, apperrors.Validation("CONFIG_INVALID_ID", "department_id 参数无效")
	}
	return &id, nil
}

func (h *ConfigHandler) GetPublicHomeQuestions(w http.ResponseWriter, r *http.Request) {
	dept, err := questionDepartment(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	items, err := h.svc.PublicHomeQuestions(r.Context(), dept)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	response.WriteOK(w, items)
}

func (h *ConfigHandler) HomeQuestions(w http.ResponseWriter, r *http.Request) {
	dept, err := questionDepartment(r)
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	var config *service.HomeQuestionsResponse
	if r.Method == http.MethodPut {
		var req service.UpdateHomeQuestionsRequest
		if err := decodeJSON(r, &req); err != nil {
			response.WriteError(w, r, err)
			return
		}
		config, err = h.svc.UpdateHomeQuestions(r.Context(), dept, req)
	} else {
		config, err = h.svc.GetHomeQuestions(r.Context(), dept)
	}
	if err != nil {
		response.WriteError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	response.WriteOK(w, config)
}
