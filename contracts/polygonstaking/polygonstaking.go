// Code generated - DO NOT EDIT.
// This file is a generated binding and any manual changes will be lost.

package polygonstaking

import (
	"errors"
	"math/big"
	"strings"

	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/event"
)

// Reference imports to suppress errors if they are not otherwise used.
var (
	_ = errors.New
	_ = big.NewInt
	_ = strings.NewReader
	_ = ethereum.NotFound
	_ = bind.Bind
	_ = common.Big1
	_ = types.BloomLookup
	_ = event.NewSubscription
	_ = abi.ConvertType
)

// PolygonstakingMetaData contains all meta data concerning the Polygonstaking contract.
var PolygonstakingMetaData = &bind.MetaData{
	ABI: "[{\"type\":\"event\",\"name\":\"SignerUpdated\",\"inputs\":[{\"name\":\"validatorId\",\"type\":\"uint256\",\"indexed\":true,\"internalType\":\"uint256\"},{\"name\":\"nonce\",\"type\":\"uint256\",\"indexed\":false,\"internalType\":\"uint256\"},{\"name\":\"oldSigner\",\"type\":\"address\",\"indexed\":true,\"internalType\":\"address\"},{\"name\":\"newSigner\",\"type\":\"address\",\"indexed\":true,\"internalType\":\"address\"},{\"name\":\"signerPubkey\",\"type\":\"bytes\",\"indexed\":false,\"internalType\":\"bytes\"}],\"anonymous\":false},{\"type\":\"event\",\"name\":\"StakeUpdate\",\"inputs\":[{\"name\":\"validatorId\",\"type\":\"uint256\",\"indexed\":true,\"internalType\":\"uint256\"},{\"name\":\"nonce\",\"type\":\"uint256\",\"indexed\":true,\"internalType\":\"uint256\"},{\"name\":\"stake\",\"type\":\"uint256\",\"indexed\":false,\"internalType\":\"uint256\"},{\"name\":\"landed\",\"type\":\"uint256\",\"indexed\":false,\"internalType\":\"uint256\"}],\"anonymous\":false},{\"type\":\"event\",\"name\":\"ValidatorExited\",\"inputs\":[{\"name\":\"validatorId\",\"type\":\"uint256\",\"indexed\":true,\"internalType\":\"uint256\"},{\"name\":\"nonce\",\"type\":\"uint256\",\"indexed\":false,\"internalType\":\"uint256\"}],\"anonymous\":false},{\"type\":\"event\",\"name\":\"ValidatorRegistered\",\"inputs\":[{\"name\":\"validatorId\",\"type\":\"uint256\",\"indexed\":true,\"internalType\":\"uint256\"},{\"name\":\"nonce\",\"type\":\"uint256\",\"indexed\":false,\"internalType\":\"uint256\"},{\"name\":\"signer\",\"type\":\"address\",\"indexed\":true,\"internalType\":\"address\"},{\"name\":\"signerPubkey\",\"type\":\"bytes\",\"indexed\":false,\"internalType\":\"bytes\"}],\"anonymous\":false}]",
}

// PolygonstakingABI is the input ABI used to generate the binding from.
// Deprecated: Use PolygonstakingMetaData.ABI instead.
var PolygonstakingABI = PolygonstakingMetaData.ABI

// Polygonstaking is an auto generated Go binding around an Ethereum contract.
type Polygonstaking struct {
	PolygonstakingCaller     // Read-only binding to the contract
	PolygonstakingTransactor // Write-only binding to the contract
	PolygonstakingFilterer   // Log filterer for contract events
}

// PolygonstakingCaller is an auto generated read-only Go binding around an Ethereum contract.
type PolygonstakingCaller struct {
	contract *bind.BoundContract // Generic contract wrapper for the low level calls
}

// PolygonstakingTransactor is an auto generated write-only Go binding around an Ethereum contract.
type PolygonstakingTransactor struct {
	contract *bind.BoundContract // Generic contract wrapper for the low level calls
}

// PolygonstakingFilterer is an auto generated log filtering Go binding around an Ethereum contract events.
type PolygonstakingFilterer struct {
	contract *bind.BoundContract // Generic contract wrapper for the low level calls
}

// PolygonstakingSession is an auto generated Go binding around an Ethereum contract,
// with pre-set call and transact options.
type PolygonstakingSession struct {
	Contract     *Polygonstaking   // Generic contract binding to set the session for
	CallOpts     bind.CallOpts     // Call options to use throughout this session
	TransactOpts bind.TransactOpts // Transaction auth options to use throughout this session
}

// PolygonstakingCallerSession is an auto generated read-only Go binding around an Ethereum contract,
// with pre-set call options.
type PolygonstakingCallerSession struct {
	Contract *PolygonstakingCaller // Generic contract caller binding to set the session for
	CallOpts bind.CallOpts         // Call options to use throughout this session
}

// PolygonstakingTransactorSession is an auto generated write-only Go binding around an Ethereum contract,
// with pre-set transact options.
type PolygonstakingTransactorSession struct {
	Contract     *PolygonstakingTransactor // Generic contract transactor binding to set the session for
	TransactOpts bind.TransactOpts         // Transaction auth options to use throughout this session
}

// PolygonstakingRaw is an auto generated low-level Go binding around an Ethereum contract.
type PolygonstakingRaw struct {
	Contract *Polygonstaking // Generic contract binding to access the raw methods on
}

// PolygonstakingCallerRaw is an auto generated low-level read-only Go binding around an Ethereum contract.
type PolygonstakingCallerRaw struct {
	Contract *PolygonstakingCaller // Generic read-only contract binding to access the raw methods on
}

// PolygonstakingTransactorRaw is an auto generated low-level write-only Go binding around an Ethereum contract.
type PolygonstakingTransactorRaw struct {
	Contract *PolygonstakingTransactor // Generic write-only contract binding to access the raw methods on
}

// NewPolygonstaking creates a new instance of Polygonstaking, bound to a specific deployed contract.
func NewPolygonstaking(address common.Address, backend bind.ContractBackend) (*Polygonstaking, error) {
	contract, err := bindPolygonstaking(address, backend, backend, backend)
	if err != nil {
		return nil, err
	}
	return &Polygonstaking{PolygonstakingCaller: PolygonstakingCaller{contract: contract}, PolygonstakingTransactor: PolygonstakingTransactor{contract: contract}, PolygonstakingFilterer: PolygonstakingFilterer{contract: contract}}, nil
}

// NewPolygonstakingCaller creates a new read-only instance of Polygonstaking, bound to a specific deployed contract.
func NewPolygonstakingCaller(address common.Address, caller bind.ContractCaller) (*PolygonstakingCaller, error) {
	contract, err := bindPolygonstaking(address, caller, nil, nil)
	if err != nil {
		return nil, err
	}
	return &PolygonstakingCaller{contract: contract}, nil
}

// NewPolygonstakingTransactor creates a new write-only instance of Polygonstaking, bound to a specific deployed contract.
func NewPolygonstakingTransactor(address common.Address, transactor bind.ContractTransactor) (*PolygonstakingTransactor, error) {
	contract, err := bindPolygonstaking(address, nil, transactor, nil)
	if err != nil {
		return nil, err
	}
	return &PolygonstakingTransactor{contract: contract}, nil
}

// NewPolygonstakingFilterer creates a new log filterer instance of Polygonstaking, bound to a specific deployed contract.
func NewPolygonstakingFilterer(address common.Address, filterer bind.ContractFilterer) (*PolygonstakingFilterer, error) {
	contract, err := bindPolygonstaking(address, nil, nil, filterer)
	if err != nil {
		return nil, err
	}
	return &PolygonstakingFilterer{contract: contract}, nil
}

// bindPolygonstaking binds a generic wrapper to an already deployed contract.
func bindPolygonstaking(address common.Address, caller bind.ContractCaller, transactor bind.ContractTransactor, filterer bind.ContractFilterer) (*bind.BoundContract, error) {
	parsed, err := PolygonstakingMetaData.GetAbi()
	if err != nil {
		return nil, err
	}
	return bind.NewBoundContract(address, *parsed, caller, transactor, filterer), nil
}

// Call invokes the (constant) contract method with params as input values and
// sets the output to result. The result type might be a single field for simple
// returns, a slice of interfaces for anonymous returns and a struct for named
// returns.
func (_Polygonstaking *PolygonstakingRaw) Call(opts *bind.CallOpts, result *[]interface{}, method string, params ...interface{}) error {
	return _Polygonstaking.Contract.PolygonstakingCaller.contract.Call(opts, result, method, params...)
}

// Transfer initiates a plain transaction to move funds to the contract, calling
// its default method if one is available.
func (_Polygonstaking *PolygonstakingRaw) Transfer(opts *bind.TransactOpts) (*types.Transaction, error) {
	return _Polygonstaking.Contract.PolygonstakingTransactor.contract.Transfer(opts)
}

// Transact invokes the (paid) contract method with params as input values.
func (_Polygonstaking *PolygonstakingRaw) Transact(opts *bind.TransactOpts, method string, params ...interface{}) (*types.Transaction, error) {
	return _Polygonstaking.Contract.PolygonstakingTransactor.contract.Transact(opts, method, params...)
}

// Call invokes the (constant) contract method with params as input values and
// sets the output to result. The result type might be a single field for simple
// returns, a slice of interfaces for anonymous returns and a struct for named
// returns.
func (_Polygonstaking *PolygonstakingCallerRaw) Call(opts *bind.CallOpts, result *[]interface{}, method string, params ...interface{}) error {
	return _Polygonstaking.Contract.contract.Call(opts, result, method, params...)
}

// Transfer initiates a plain transaction to move funds to the contract, calling
// its default method if one is available.
func (_Polygonstaking *PolygonstakingTransactorRaw) Transfer(opts *bind.TransactOpts) (*types.Transaction, error) {
	return _Polygonstaking.Contract.contract.Transfer(opts)
}

// Transact invokes the (paid) contract method with params as input values.
func (_Polygonstaking *PolygonstakingTransactorRaw) Transact(opts *bind.TransactOpts, method string, params ...interface{}) (*types.Transaction, error) {
	return _Polygonstaking.Contract.contract.Transact(opts, method, params...)
}

// PolygonstakingSignerUpdatedIterator is returned from FilterSignerUpdated and is used to iterate over the raw logs and unpacked data for SignerUpdated events raised by the Polygonstaking contract.
type PolygonstakingSignerUpdatedIterator struct {
	Event *PolygonstakingSignerUpdated // Event containing the contract specifics and raw log

	contract *bind.BoundContract // Generic contract to use for unpacking event data
	event    string              // Event name to use for unpacking event data

	logs chan types.Log        // Log channel receiving the found contract events
	sub  ethereum.Subscription // Subscription for errors, completion and termination
	done bool                  // Whether the subscription completed delivering logs
	fail error                 // Occurred error to stop iteration
}

// Next advances the iterator to the subsequent event, returning whether there
// are any more events found. In case of a retrieval or parsing error, false is
// returned and Error() can be queried for the exact failure.
func (it *PolygonstakingSignerUpdatedIterator) Next() bool {
	// If the iterator failed, stop iterating
	if it.fail != nil {
		return false
	}
	// If the iterator completed, deliver directly whatever's available
	if it.done {
		select {
		case log := <-it.logs:
			it.Event = new(PolygonstakingSignerUpdated)
			if err := it.contract.UnpackLog(it.Event, it.event, log); err != nil {
				it.fail = err
				return false
			}
			it.Event.Raw = log
			return true

		default:
			return false
		}
	}
	// Iterator still in progress, wait for either a data or an error event
	select {
	case log := <-it.logs:
		it.Event = new(PolygonstakingSignerUpdated)
		if err := it.contract.UnpackLog(it.Event, it.event, log); err != nil {
			it.fail = err
			return false
		}
		it.Event.Raw = log
		return true

	case err := <-it.sub.Err():
		it.done = true
		it.fail = err
		return it.Next()
	}
}

// Error returns any retrieval or parsing error occurred during filtering.
func (it *PolygonstakingSignerUpdatedIterator) Error() error {
	return it.fail
}

// Close terminates the iteration process, releasing any pending underlying
// resources.
func (it *PolygonstakingSignerUpdatedIterator) Close() error {
	it.sub.Unsubscribe()
	return nil
}

// PolygonstakingSignerUpdated represents a SignerUpdated event raised by the Polygonstaking contract.
type PolygonstakingSignerUpdated struct {
	ValidatorId  *big.Int
	Nonce        *big.Int
	OldSigner    common.Address
	NewSigner    common.Address
	SignerPubkey []byte
	Raw          types.Log // Blockchain specific contextual infos
}

// FilterSignerUpdated is a free log retrieval operation binding the contract event 0xd66b734f32989e91090fa35d4645dae25f867ba34e79b817087e2bcad7a697a5.
//
// Solidity: event SignerUpdated(uint256 indexed validatorId, uint256 nonce, address indexed oldSigner, address indexed newSigner, bytes signerPubkey)
func (_Polygonstaking *PolygonstakingFilterer) FilterSignerUpdated(opts *bind.FilterOpts, validatorId []*big.Int, oldSigner []common.Address, newSigner []common.Address) (*PolygonstakingSignerUpdatedIterator, error) {

	var validatorIdRule []interface{}
	for _, validatorIdItem := range validatorId {
		validatorIdRule = append(validatorIdRule, validatorIdItem)
	}

	var oldSignerRule []interface{}
	for _, oldSignerItem := range oldSigner {
		oldSignerRule = append(oldSignerRule, oldSignerItem)
	}
	var newSignerRule []interface{}
	for _, newSignerItem := range newSigner {
		newSignerRule = append(newSignerRule, newSignerItem)
	}

	logs, sub, err := _Polygonstaking.contract.FilterLogs(opts, "SignerUpdated", validatorIdRule, oldSignerRule, newSignerRule)
	if err != nil {
		return nil, err
	}
	return &PolygonstakingSignerUpdatedIterator{contract: _Polygonstaking.contract, event: "SignerUpdated", logs: logs, sub: sub}, nil
}

// WatchSignerUpdated is a free log subscription operation binding the contract event 0xd66b734f32989e91090fa35d4645dae25f867ba34e79b817087e2bcad7a697a5.
//
// Solidity: event SignerUpdated(uint256 indexed validatorId, uint256 nonce, address indexed oldSigner, address indexed newSigner, bytes signerPubkey)
func (_Polygonstaking *PolygonstakingFilterer) WatchSignerUpdated(opts *bind.WatchOpts, sink chan<- *PolygonstakingSignerUpdated, validatorId []*big.Int, oldSigner []common.Address, newSigner []common.Address) (event.Subscription, error) {

	var validatorIdRule []interface{}
	for _, validatorIdItem := range validatorId {
		validatorIdRule = append(validatorIdRule, validatorIdItem)
	}

	var oldSignerRule []interface{}
	for _, oldSignerItem := range oldSigner {
		oldSignerRule = append(oldSignerRule, oldSignerItem)
	}
	var newSignerRule []interface{}
	for _, newSignerItem := range newSigner {
		newSignerRule = append(newSignerRule, newSignerItem)
	}

	logs, sub, err := _Polygonstaking.contract.WatchLogs(opts, "SignerUpdated", validatorIdRule, oldSignerRule, newSignerRule)
	if err != nil {
		return nil, err
	}
	return event.NewSubscription(func(quit <-chan struct{}) error {
		defer sub.Unsubscribe()
		for {
			select {
			case log := <-logs:
				// New log arrived, parse the event and forward to the user
				event := new(PolygonstakingSignerUpdated)
				if err := _Polygonstaking.contract.UnpackLog(event, "SignerUpdated", log); err != nil {
					return err
				}
				event.Raw = log

				select {
				case sink <- event:
				case err := <-sub.Err():
					return err
				case <-quit:
					return nil
				}
			case err := <-sub.Err():
				return err
			case <-quit:
				return nil
			}
		}
	}), nil
}

// ParseSignerUpdated is a log parse operation binding the contract event 0xd66b734f32989e91090fa35d4645dae25f867ba34e79b817087e2bcad7a697a5.
//
// Solidity: event SignerUpdated(uint256 indexed validatorId, uint256 nonce, address indexed oldSigner, address indexed newSigner, bytes signerPubkey)
func (_Polygonstaking *PolygonstakingFilterer) ParseSignerUpdated(log types.Log) (*PolygonstakingSignerUpdated, error) {
	event := new(PolygonstakingSignerUpdated)
	if err := _Polygonstaking.contract.UnpackLog(event, "SignerUpdated", log); err != nil {
		return nil, err
	}
	event.Raw = log
	return event, nil
}

// PolygonstakingStakeUpdateIterator is returned from FilterStakeUpdate and is used to iterate over the raw logs and unpacked data for StakeUpdate events raised by the Polygonstaking contract.
type PolygonstakingStakeUpdateIterator struct {
	Event *PolygonstakingStakeUpdate // Event containing the contract specifics and raw log

	contract *bind.BoundContract // Generic contract to use for unpacking event data
	event    string              // Event name to use for unpacking event data

	logs chan types.Log        // Log channel receiving the found contract events
	sub  ethereum.Subscription // Subscription for errors, completion and termination
	done bool                  // Whether the subscription completed delivering logs
	fail error                 // Occurred error to stop iteration
}

// Next advances the iterator to the subsequent event, returning whether there
// are any more events found. In case of a retrieval or parsing error, false is
// returned and Error() can be queried for the exact failure.
func (it *PolygonstakingStakeUpdateIterator) Next() bool {
	// If the iterator failed, stop iterating
	if it.fail != nil {
		return false
	}
	// If the iterator completed, deliver directly whatever's available
	if it.done {
		select {
		case log := <-it.logs:
			it.Event = new(PolygonstakingStakeUpdate)
			if err := it.contract.UnpackLog(it.Event, it.event, log); err != nil {
				it.fail = err
				return false
			}
			it.Event.Raw = log
			return true

		default:
			return false
		}
	}
	// Iterator still in progress, wait for either a data or an error event
	select {
	case log := <-it.logs:
		it.Event = new(PolygonstakingStakeUpdate)
		if err := it.contract.UnpackLog(it.Event, it.event, log); err != nil {
			it.fail = err
			return false
		}
		it.Event.Raw = log
		return true

	case err := <-it.sub.Err():
		it.done = true
		it.fail = err
		return it.Next()
	}
}

// Error returns any retrieval or parsing error occurred during filtering.
func (it *PolygonstakingStakeUpdateIterator) Error() error {
	return it.fail
}

// Close terminates the iteration process, releasing any pending underlying
// resources.
func (it *PolygonstakingStakeUpdateIterator) Close() error {
	it.sub.Unsubscribe()
	return nil
}

// PolygonstakingStakeUpdate represents a StakeUpdate event raised by the Polygonstaking contract.
type PolygonstakingStakeUpdate struct {
	ValidatorId *big.Int
	Nonce       *big.Int
	Stake       *big.Int
	Landed      *big.Int
	Raw         types.Log // Blockchain specific contextual infos
}

// FilterStakeUpdate is a free log retrieval operation binding the contract event 0xaae3bb740f1bab6cd5e9c645fba4222f16366b54cf6c37a08e5be8f08390744a.
//
// Solidity: event StakeUpdate(uint256 indexed validatorId, uint256 indexed nonce, uint256 stake, uint256 landed)
func (_Polygonstaking *PolygonstakingFilterer) FilterStakeUpdate(opts *bind.FilterOpts, validatorId []*big.Int, nonce []*big.Int) (*PolygonstakingStakeUpdateIterator, error) {

	var validatorIdRule []interface{}
	for _, validatorIdItem := range validatorId {
		validatorIdRule = append(validatorIdRule, validatorIdItem)
	}
	var nonceRule []interface{}
	for _, nonceItem := range nonce {
		nonceRule = append(nonceRule, nonceItem)
	}

	logs, sub, err := _Polygonstaking.contract.FilterLogs(opts, "StakeUpdate", validatorIdRule, nonceRule)
	if err != nil {
		return nil, err
	}
	return &PolygonstakingStakeUpdateIterator{contract: _Polygonstaking.contract, event: "StakeUpdate", logs: logs, sub: sub}, nil
}

// WatchStakeUpdate is a free log subscription operation binding the contract event 0xaae3bb740f1bab6cd5e9c645fba4222f16366b54cf6c37a08e5be8f08390744a.
//
// Solidity: event StakeUpdate(uint256 indexed validatorId, uint256 indexed nonce, uint256 stake, uint256 landed)
func (_Polygonstaking *PolygonstakingFilterer) WatchStakeUpdate(opts *bind.WatchOpts, sink chan<- *PolygonstakingStakeUpdate, validatorId []*big.Int, nonce []*big.Int) (event.Subscription, error) {

	var validatorIdRule []interface{}
	for _, validatorIdItem := range validatorId {
		validatorIdRule = append(validatorIdRule, validatorIdItem)
	}
	var nonceRule []interface{}
	for _, nonceItem := range nonce {
		nonceRule = append(nonceRule, nonceItem)
	}

	logs, sub, err := _Polygonstaking.contract.WatchLogs(opts, "StakeUpdate", validatorIdRule, nonceRule)
	if err != nil {
		return nil, err
	}
	return event.NewSubscription(func(quit <-chan struct{}) error {
		defer sub.Unsubscribe()
		for {
			select {
			case log := <-logs:
				// New log arrived, parse the event and forward to the user
				event := new(PolygonstakingStakeUpdate)
				if err := _Polygonstaking.contract.UnpackLog(event, "StakeUpdate", log); err != nil {
					return err
				}
				event.Raw = log

				select {
				case sink <- event:
				case err := <-sub.Err():
					return err
				case <-quit:
					return nil
				}
			case err := <-sub.Err():
				return err
			case <-quit:
				return nil
			}
		}
	}), nil
}

// ParseStakeUpdate is a log parse operation binding the contract event 0xaae3bb740f1bab6cd5e9c645fba4222f16366b54cf6c37a08e5be8f08390744a.
//
// Solidity: event StakeUpdate(uint256 indexed validatorId, uint256 indexed nonce, uint256 stake, uint256 landed)
func (_Polygonstaking *PolygonstakingFilterer) ParseStakeUpdate(log types.Log) (*PolygonstakingStakeUpdate, error) {
	event := new(PolygonstakingStakeUpdate)
	if err := _Polygonstaking.contract.UnpackLog(event, "StakeUpdate", log); err != nil {
		return nil, err
	}
	event.Raw = log
	return event, nil
}

// PolygonstakingValidatorExitedIterator is returned from FilterValidatorExited and is used to iterate over the raw logs and unpacked data for ValidatorExited events raised by the Polygonstaking contract.
type PolygonstakingValidatorExitedIterator struct {
	Event *PolygonstakingValidatorExited // Event containing the contract specifics and raw log

	contract *bind.BoundContract // Generic contract to use for unpacking event data
	event    string              // Event name to use for unpacking event data

	logs chan types.Log        // Log channel receiving the found contract events
	sub  ethereum.Subscription // Subscription for errors, completion and termination
	done bool                  // Whether the subscription completed delivering logs
	fail error                 // Occurred error to stop iteration
}

// Next advances the iterator to the subsequent event, returning whether there
// are any more events found. In case of a retrieval or parsing error, false is
// returned and Error() can be queried for the exact failure.
func (it *PolygonstakingValidatorExitedIterator) Next() bool {
	// If the iterator failed, stop iterating
	if it.fail != nil {
		return false
	}
	// If the iterator completed, deliver directly whatever's available
	if it.done {
		select {
		case log := <-it.logs:
			it.Event = new(PolygonstakingValidatorExited)
			if err := it.contract.UnpackLog(it.Event, it.event, log); err != nil {
				it.fail = err
				return false
			}
			it.Event.Raw = log
			return true

		default:
			return false
		}
	}
	// Iterator still in progress, wait for either a data or an error event
	select {
	case log := <-it.logs:
		it.Event = new(PolygonstakingValidatorExited)
		if err := it.contract.UnpackLog(it.Event, it.event, log); err != nil {
			it.fail = err
			return false
		}
		it.Event.Raw = log
		return true

	case err := <-it.sub.Err():
		it.done = true
		it.fail = err
		return it.Next()
	}
}

// Error returns any retrieval or parsing error occurred during filtering.
func (it *PolygonstakingValidatorExitedIterator) Error() error {
	return it.fail
}

// Close terminates the iteration process, releasing any pending underlying
// resources.
func (it *PolygonstakingValidatorExitedIterator) Close() error {
	it.sub.Unsubscribe()
	return nil
}

// PolygonstakingValidatorExited represents a ValidatorExited event raised by the Polygonstaking contract.
type PolygonstakingValidatorExited struct {
	ValidatorId *big.Int
	Nonce       *big.Int
	Raw         types.Log // Blockchain specific contextual infos
}

// FilterValidatorExited is a free log retrieval operation binding the contract event 0xa03a0e9962a5ae9a6e485dcf822e22ffda3006a763b642f43d99b30ca93c3b9e.
//
// Solidity: event ValidatorExited(uint256 indexed validatorId, uint256 nonce)
func (_Polygonstaking *PolygonstakingFilterer) FilterValidatorExited(opts *bind.FilterOpts, validatorId []*big.Int) (*PolygonstakingValidatorExitedIterator, error) {

	var validatorIdRule []interface{}
	for _, validatorIdItem := range validatorId {
		validatorIdRule = append(validatorIdRule, validatorIdItem)
	}

	logs, sub, err := _Polygonstaking.contract.FilterLogs(opts, "ValidatorExited", validatorIdRule)
	if err != nil {
		return nil, err
	}
	return &PolygonstakingValidatorExitedIterator{contract: _Polygonstaking.contract, event: "ValidatorExited", logs: logs, sub: sub}, nil
}

// WatchValidatorExited is a free log subscription operation binding the contract event 0xa03a0e9962a5ae9a6e485dcf822e22ffda3006a763b642f43d99b30ca93c3b9e.
//
// Solidity: event ValidatorExited(uint256 indexed validatorId, uint256 nonce)
func (_Polygonstaking *PolygonstakingFilterer) WatchValidatorExited(opts *bind.WatchOpts, sink chan<- *PolygonstakingValidatorExited, validatorId []*big.Int) (event.Subscription, error) {

	var validatorIdRule []interface{}
	for _, validatorIdItem := range validatorId {
		validatorIdRule = append(validatorIdRule, validatorIdItem)
	}

	logs, sub, err := _Polygonstaking.contract.WatchLogs(opts, "ValidatorExited", validatorIdRule)
	if err != nil {
		return nil, err
	}
	return event.NewSubscription(func(quit <-chan struct{}) error {
		defer sub.Unsubscribe()
		for {
			select {
			case log := <-logs:
				// New log arrived, parse the event and forward to the user
				event := new(PolygonstakingValidatorExited)
				if err := _Polygonstaking.contract.UnpackLog(event, "ValidatorExited", log); err != nil {
					return err
				}
				event.Raw = log

				select {
				case sink <- event:
				case err := <-sub.Err():
					return err
				case <-quit:
					return nil
				}
			case err := <-sub.Err():
				return err
			case <-quit:
				return nil
			}
		}
	}), nil
}

// ParseValidatorExited is a log parse operation binding the contract event 0xa03a0e9962a5ae9a6e485dcf822e22ffda3006a763b642f43d99b30ca93c3b9e.
//
// Solidity: event ValidatorExited(uint256 indexed validatorId, uint256 nonce)
func (_Polygonstaking *PolygonstakingFilterer) ParseValidatorExited(log types.Log) (*PolygonstakingValidatorExited, error) {
	event := new(PolygonstakingValidatorExited)
	if err := _Polygonstaking.contract.UnpackLog(event, "ValidatorExited", log); err != nil {
		return nil, err
	}
	event.Raw = log
	return event, nil
}

// PolygonstakingValidatorRegisteredIterator is returned from FilterValidatorRegistered and is used to iterate over the raw logs and unpacked data for ValidatorRegistered events raised by the Polygonstaking contract.
type PolygonstakingValidatorRegisteredIterator struct {
	Event *PolygonstakingValidatorRegistered // Event containing the contract specifics and raw log

	contract *bind.BoundContract // Generic contract to use for unpacking event data
	event    string              // Event name to use for unpacking event data

	logs chan types.Log        // Log channel receiving the found contract events
	sub  ethereum.Subscription // Subscription for errors, completion and termination
	done bool                  // Whether the subscription completed delivering logs
	fail error                 // Occurred error to stop iteration
}

// Next advances the iterator to the subsequent event, returning whether there
// are any more events found. In case of a retrieval or parsing error, false is
// returned and Error() can be queried for the exact failure.
func (it *PolygonstakingValidatorRegisteredIterator) Next() bool {
	// If the iterator failed, stop iterating
	if it.fail != nil {
		return false
	}
	// If the iterator completed, deliver directly whatever's available
	if it.done {
		select {
		case log := <-it.logs:
			it.Event = new(PolygonstakingValidatorRegistered)
			if err := it.contract.UnpackLog(it.Event, it.event, log); err != nil {
				it.fail = err
				return false
			}
			it.Event.Raw = log
			return true

		default:
			return false
		}
	}
	// Iterator still in progress, wait for either a data or an error event
	select {
	case log := <-it.logs:
		it.Event = new(PolygonstakingValidatorRegistered)
		if err := it.contract.UnpackLog(it.Event, it.event, log); err != nil {
			it.fail = err
			return false
		}
		it.Event.Raw = log
		return true

	case err := <-it.sub.Err():
		it.done = true
		it.fail = err
		return it.Next()
	}
}

// Error returns any retrieval or parsing error occurred during filtering.
func (it *PolygonstakingValidatorRegisteredIterator) Error() error {
	return it.fail
}

// Close terminates the iteration process, releasing any pending underlying
// resources.
func (it *PolygonstakingValidatorRegisteredIterator) Close() error {
	it.sub.Unsubscribe()
	return nil
}

// PolygonstakingValidatorRegistered represents a ValidatorRegistered event raised by the Polygonstaking contract.
type PolygonstakingValidatorRegistered struct {
	ValidatorId  *big.Int
	Nonce        *big.Int
	Signer       common.Address
	SignerPubkey []byte
	Raw          types.Log // Blockchain specific contextual infos
}

// FilterValidatorRegistered is a free log retrieval operation binding the contract event 0xe6884c52b7d6c9105b082fb8bac7b351c964d43c7942829c56a626168e493462.
//
// Solidity: event ValidatorRegistered(uint256 indexed validatorId, uint256 nonce, address indexed signer, bytes signerPubkey)
func (_Polygonstaking *PolygonstakingFilterer) FilterValidatorRegistered(opts *bind.FilterOpts, validatorId []*big.Int, signer []common.Address) (*PolygonstakingValidatorRegisteredIterator, error) {

	var validatorIdRule []interface{}
	for _, validatorIdItem := range validatorId {
		validatorIdRule = append(validatorIdRule, validatorIdItem)
	}

	var signerRule []interface{}
	for _, signerItem := range signer {
		signerRule = append(signerRule, signerItem)
	}

	logs, sub, err := _Polygonstaking.contract.FilterLogs(opts, "ValidatorRegistered", validatorIdRule, signerRule)
	if err != nil {
		return nil, err
	}
	return &PolygonstakingValidatorRegisteredIterator{contract: _Polygonstaking.contract, event: "ValidatorRegistered", logs: logs, sub: sub}, nil
}

// WatchValidatorRegistered is a free log subscription operation binding the contract event 0xe6884c52b7d6c9105b082fb8bac7b351c964d43c7942829c56a626168e493462.
//
// Solidity: event ValidatorRegistered(uint256 indexed validatorId, uint256 nonce, address indexed signer, bytes signerPubkey)
func (_Polygonstaking *PolygonstakingFilterer) WatchValidatorRegistered(opts *bind.WatchOpts, sink chan<- *PolygonstakingValidatorRegistered, validatorId []*big.Int, signer []common.Address) (event.Subscription, error) {

	var validatorIdRule []interface{}
	for _, validatorIdItem := range validatorId {
		validatorIdRule = append(validatorIdRule, validatorIdItem)
	}

	var signerRule []interface{}
	for _, signerItem := range signer {
		signerRule = append(signerRule, signerItem)
	}

	logs, sub, err := _Polygonstaking.contract.WatchLogs(opts, "ValidatorRegistered", validatorIdRule, signerRule)
	if err != nil {
		return nil, err
	}
	return event.NewSubscription(func(quit <-chan struct{}) error {
		defer sub.Unsubscribe()
		for {
			select {
			case log := <-logs:
				// New log arrived, parse the event and forward to the user
				event := new(PolygonstakingValidatorRegistered)
				if err := _Polygonstaking.contract.UnpackLog(event, "ValidatorRegistered", log); err != nil {
					return err
				}
				event.Raw = log

				select {
				case sink <- event:
				case err := <-sub.Err():
					return err
				case <-quit:
					return nil
				}
			case err := <-sub.Err():
				return err
			case <-quit:
				return nil
			}
		}
	}), nil
}

// ParseValidatorRegistered is a log parse operation binding the contract event 0xe6884c52b7d6c9105b082fb8bac7b351c964d43c7942829c56a626168e493462.
//
// Solidity: event ValidatorRegistered(uint256 indexed validatorId, uint256 nonce, address indexed signer, bytes signerPubkey)
func (_Polygonstaking *PolygonstakingFilterer) ParseValidatorRegistered(log types.Log) (*PolygonstakingValidatorRegistered, error) {
	event := new(PolygonstakingValidatorRegistered)
	if err := _Polygonstaking.contract.UnpackLog(event, "ValidatorRegistered", log); err != nil {
		return nil, err
	}
	event.Raw = log
	return event, nil
}
