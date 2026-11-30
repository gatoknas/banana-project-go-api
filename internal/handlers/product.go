package handlers

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"go.uber.org/zap"
	"org.banana.project/api/internal/middleware"
	"org.banana.project/api/internal/service"
)

type ProductHandler struct {
	service *service.ProductService
	logger  *zap.Logger
}

func NewProductHandler(s *service.ProductService, logger *zap.Logger) *ProductHandler {
	return &ProductHandler{
		service: s,
		logger:  logger,
	}
}

// Create handles POST /api/v1/products
// @Summary      Create a new product
// @Description  Creates a new product in the catalog and initializes its inventory to zero. Requires the ayurami-admin role.
// @Tags         products
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        product  body      service.ProductRequest  true  "Product Creation Payload"
// @Success      201      {object}  handlers.MessageResponse
// @Failure      400      {string}  string "Bad request: invalid JSON payload or missing name"
// @Failure      500      {string}  string "Internal server error"
// @Router       /api/v1/products [post]
func (h *ProductHandler) Create(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	log := middleware.LoggerWithTrace(ctx, h.logger)
	var req service.ProductRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		log.Error("failed to decode product request", zap.Error(err))
		http.Error(w, "Bad request: invalid JSON payload", http.StatusBadRequest)
		return
	}

	id, err := h.service.CreateProduct(ctx, req)
	if err != nil {
		if err.Error() == "name is required" {
			log.Warn("product creation failed: name is required")
			http.Error(w, fmt.Sprintf("Bad request: %v", err), http.StatusBadRequest)
			return
		}
		log.Error("failed to create product", zap.Error(err))
		http.Error(w, fmt.Sprintf("Failed to create product: %v", err), http.StatusInternalServerError)
		return
	}

	log.Info("database record inserted",
		zap.String("event", "db_insert_success"),
		zap.String("entity", "product"),
		zap.Int64("id", id),
		zap.String("name", req.Name),
		zap.Int64("category_id", req.CategoryID),
		zap.Float64("sell_price", req.SellPrice),
	)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	if err := json.NewEncoder(w).Encode(MessageResponse{
		Status:  "success",
		Message: "Product created successfully",
		ID:      id,
	}); err != nil {
		log.Error("failed to encode product creation response", zap.Error(err))
	}
}

// List handles GET /api/v1/products
// @Summary      List products
// @Description  Retrieves all products ordered alphabetically by name. Requires the ayurami-admin or ayurami-salesperson role.
// @Tags         products
// @Produce      json
// @Security     BearerAuth
// @Success      200      {array}   models.Product
// @Failure      500      {string}  string "Internal server error"
// @Router       /api/v1/products [get]
func (h *ProductHandler) List(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	log := middleware.LoggerWithTrace(ctx, h.logger)
	products, err := h.service.ListProducts(ctx)
	if err != nil {
		log.Error("failed to list products", zap.Error(err))
		http.Error(w, fmt.Sprintf("Failed to query products: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(products); err != nil {
		log.Error("failed to encode product list response", zap.Error(err))
	}
}

// Get handles GET /api/v1/products/{id}
// @Summary      Get a product by ID
// @Description  Retrieves detailed information of a single product. Requires the ayurami-admin or ayurami-salesperson role.
// @Tags         products
// @Produce      json
// @Security     BearerAuth
// @Param        id       path      int  true  "Product ID"
// @Success      200      {object}  models.Product
// @Failure      400      {string}  string "Bad request: invalid product ID"
// @Failure      404      {string}  string "Product not found"
// @Failure      500      {string}  string "Internal server error"
// @Router       /api/v1/products/{id} [get]
func (h *ProductHandler) Get(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	log := middleware.LoggerWithTrace(ctx, h.logger)
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		log.Warn("invalid product ID in get request", zap.String("id_str", idStr), zap.Error(err))
		http.Error(w, "Bad request: invalid product ID", http.StatusBadRequest)
		return
	}

	p, err := h.service.GetProduct(ctx, id)
	if err == sql.ErrNoRows {
		log.Info("product not found", zap.Int64("id", id))
		http.Error(w, "Product not found", http.StatusNotFound)
		return
	} else if err != nil {
		log.Error("failed to query product", zap.Int64("id", id), zap.Error(err))
		http.Error(w, fmt.Sprintf("Failed to query product: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(p); err != nil {
		log.Error("failed to encode product response", zap.Error(err))
	}
}

// Update handles PUT /api/v1/products/{id}
// @Summary      Update a product
// @Description  Updates an existing product's fields. Requires the ayurami-admin role.
// @Tags         products
// @Accept       json
// @Produce      json
// @Security     BearerAuth
// @Param        id       path      int             true  "Product ID"
// @Param        product  body      service.ProductRequest  true  "Product Update Payload"
// @Success      200      {object}  handlers.MessageResponse
// @Failure      400      {string}  string "Bad request: invalid ID or invalid JSON payload or missing name"
// @Failure      404      {string}  string "Product not found"
// @Failure      500      {string}  string "Internal server error"
// @Router       /api/v1/products/{id} [put]
func (h *ProductHandler) Update(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	log := middleware.LoggerWithTrace(ctx, h.logger)
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		log.Warn("invalid product ID in update request", zap.String("id_str", idStr), zap.Error(err))
		http.Error(w, "Bad request: invalid product ID", http.StatusBadRequest)
		return
	}

	var req service.ProductRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		log.Error("failed to decode product update request", zap.Int64("id", id), zap.Error(err))
		http.Error(w, "Bad request: invalid JSON payload", http.StatusBadRequest)
		return
	}

	err = h.service.UpdateProduct(ctx, id, req)
	if err == sql.ErrNoRows {
		log.Info("product to update not found", zap.Int64("id", id))
		http.Error(w, "Product not found", http.StatusNotFound)
		return
	} else if err != nil {
		if err.Error() == "name is required" {
			log.Warn("product update failed: name is required", zap.Int64("id", id))
			http.Error(w, fmt.Sprintf("Bad request: %v", err), http.StatusBadRequest)
			return
		}
		log.Error("failed to update product", zap.Int64("id", id), zap.Error(err))
		http.Error(w, fmt.Sprintf("Failed to update product: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(MessageResponse{
		Status:  "success",
		Message: "Product updated successfully",
	}); err != nil {
		log.Error("failed to encode product update response", zap.Error(err))
	}
}

// Delete handles DELETE /api/v1/products/{id}
// @Summary      Delete a product
// @Description  Deletes a product along with all associated inventory, recipe entries, and allowed additions. Requires the ayurami-admin role.
// @Tags         products
// @Produce      json
// @Security     BearerAuth
// @Param        id       path      int  true  "Product ID"
// @Success      200      {object}  handlers.MessageResponse
// @Failure      400      {string}  string "Bad request: invalid ID"
// @Failure      404      {string}  string "Product not found"
// @Failure      500      {string}  string "Internal server error"
// @Router       /api/v1/products/{id} [delete]
func (h *ProductHandler) Delete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	log := middleware.LoggerWithTrace(ctx, h.logger)
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		log.Warn("invalid product ID in delete request", zap.String("id_str", idStr), zap.Error(err))
		http.Error(w, "Bad request: invalid product ID", http.StatusBadRequest)
		return
	}

	err = h.service.DeleteProduct(ctx, id)
	if err == sql.ErrNoRows {
		log.Info("product to delete not found", zap.Int64("id", id))
		http.Error(w, "Product not found", http.StatusNotFound)
		return
	} else if err != nil {
		log.Error("failed to delete product", zap.Int64("id", id), zap.Error(err))
		http.Error(w, fmt.Sprintf("Failed to delete product: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(MessageResponse{
		Status:  "success",
		Message: "Product deleted successfully",
	}); err != nil {
		log.Error("failed to encode product delete response", zap.Error(err))
	}
}
